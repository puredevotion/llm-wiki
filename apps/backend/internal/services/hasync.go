package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"llm-wiki/apps/backend/internal/clients/homeassistant"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// Two-way sync between kbase and Home Assistant (ADR 0004 connectors).
//
// Only flagged items sync: a task with ha_list (a todo entity) and a timeline event with
// metadata.ha_calendar (a calendar entity). Changes are detected by content hash against a snapshot
// kept per item (Home Assistant has no modified time for todo items). When both sides changed since
// the last sync the later change wins; a deletion on one side is marked and surfaced, never
// propagated (the client interface below has no delete on purpose). Completed status syncs both
// ways like any other field. Recurring calendar events are skipped entirely.

// HAClient is the part of the Home Assistant client the sync uses. It deliberately offers no
// delete: removing an item on one side must never silently remove it on the other.
type HAClient interface {
	TodoItems(ctx context.Context, entity string) ([]homeassistant.TodoItem, error)
	AddTodoItem(ctx context.Context, entity, summary, description string) (string, error)
	UpdateTodoItem(ctx context.Context, entity, uid string, u homeassistant.TodoUpdate) error
	CalendarEvents(ctx context.Context, entity string, start, end time.Time) ([]homeassistant.CalendarEvent, error)
	CreateCalendarEvent(ctx context.Context, entity string, ev homeassistant.NewCalendarEvent) (string, error)
	UpdateCalendarEvent(ctx context.Context, entity, uid string, ev homeassistant.NewCalendarEvent) error
	HALocation(ctx context.Context) (*time.Location, error)
}

// HACredentials is the part of ConnectorService the sync needs.
type HACredentials interface {
	Credentials(ctx context.Context, kind string) (config, secrets map[string]string, err error)
}

// HAEventStore is the timeline the calendar sync reads and writes (*TimelineService).
type HAEventStore interface {
	RecordEvent(ctx context.Context, e *domain.Event) error
	GetEvent(ctx context.Context, id string) (*domain.Event, error)
	FetchTimeline(ctx context.Context, startsAt, endsAt *time.Time, limit int) ([]*domain.Event, error)
}

// ---- pure reconcile ------------------------------------------------------

// SyncSide is what the sync sees of one side of an item: whether it exists, a hash of its synced
// content, and when it last changed (kbase updated_at, or the time the sync observed the change).
type SyncSide struct {
	Present bool
	Hash    string
	At      time.Time
}

// SyncAction is what to do for one item.
type SyncAction int

const (
	ActNone          SyncAction = iota
	ActCreateInHA               // new in kbase
	ActCreateInKB               // new in Home Assistant
	ActPushToHA                 // kbase side wins
	ActPullToKB                 // Home Assistant side wins
	ActRebaseline               // both sides already agree: only record the snapshot
	ActMarkKBDeleted            // gone in kbase: mark and surface, keep the HA item
	ActMarkHADeleted            // gone in Home Assistant: mark and surface, keep the kbase item
	ActDropMapping              // gone on both sides: forget the mapping
)

var actionNames = [...]string{"none", "create_in_ha", "create_in_kb", "push_to_ha", "pull_to_kb", "rebaseline", "mark_kb_deleted", "mark_ha_deleted", "drop_mapping"}

func (a SyncAction) String() string {
	if a < 0 || int(a) >= len(actionNames) {
		return "unknown"
	}
	return actionNames[a]
}

// Reconcile decides what to do for one item from the two sides and the snapshot of the last sync
// (nil when the item was never synced). It has no side effects.
//
// A deletion is never propagated: it becomes a mark that stays until the owner resolves it. When
// both sides changed to different content the side with the later At wins; a tie goes to kbase.
func Reconcile(kb, ha SyncSide, snap *domain.HASyncItem) SyncAction {
	if snap == nil {
		switch {
		case kb.Present && ha.Present:
			if kb.Hash == ha.Hash {
				return ActRebaseline
			}
			return latestWins(kb, ha)
		case kb.Present:
			return ActCreateInHA
		case ha.Present:
			return ActCreateInKB
		}
		return ActNone
	}
	if !kb.Present && !ha.Present {
		return ActDropMapping
	}
	if snap.State != domain.HASyncSynced {
		return ActNone // already marked and surfaced; stays until resolved
	}
	switch {
	case !kb.Present:
		return ActMarkKBDeleted
	case !ha.Present:
		return ActMarkHADeleted
	}
	kbChanged, haChanged := kb.Hash != snap.KBHash, ha.Hash != snap.HAHash
	switch {
	case !kbChanged && !haChanged:
		return ActNone
	case kbChanged && !haChanged:
		return ActPushToHA
	case haChanged && !kbChanged:
		return ActPullToKB
	case kb.Hash == ha.Hash:
		return ActRebaseline
	}
	return latestWins(kb, ha)
}

func latestWins(kb, ha SyncSide) SyncAction {
	if ha.At.After(kb.At) {
		return ActPullToKB
	}
	return ActPushToHA
}

// contentHash hashes already-normalised parts.
func contentHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// todoHash is the hash of what a task and a todo item share: title, notes and done.
func todoHash(title, notes string, done bool) string {
	d := "0"
	if done {
		d = "1"
	}
	return contentHash(strings.TrimSpace(title), strings.TrimSpace(notes), d)
}

func taskHash(t *domain.Task) string {
	return todoHash(t.Title, t.Notes, t.Status == domain.TaskDone)
}

func todoItemHash(it homeassistant.TodoItem) string {
	return todoHash(it.Summary, it.Description, it.Status == homeassistant.TodoCompleted)
}

// ---- service -------------------------------------------------------------

// HASyncReport is the outcome of one sync run.
type HASyncReport struct {
	// Counts by "<kind>.<action>", for example "task.push_to_ha".
	Counts  map[string]int `json:"counts"`
	Errors  []string       `json:"errors,omitempty"`
	Skipped bool           `json:"skipped,omitempty"` // Home Assistant is not configured
}

func (r *HASyncReport) inc(kind string, a SyncAction) {
	if r.Counts == nil {
		r.Counts = map[string]int{}
	}
	r.Counts[kind+"."+a.String()]++
}

func (r *HASyncReport) fail(format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf(format, args...))
}

// HASyncService runs the two-way sync.
type HASyncService struct {
	creds     HACredentials
	tasks     repositories.TaskRepository
	taskSvc   *TaskService
	events    HAEventStore
	repo      repositories.HASyncRepository
	newClient func(baseURL, token string) (HAClient, error)
	now       func() time.Time
	logger    *slog.Logger
	mu        sync.Mutex
	// Lists and calendars that are synced even when no kbase item is flagged for them yet, so new
	// Home Assistant items come in. Items still only sync for these or for flagged kbase items.
	todoLists, calendars []string
}

// WithEntities sets the todo lists and calendars whose Home Assistant items are imported into
// kbase (for example todo.house_tasks and calendar.house_duties).
func (s *HASyncService) WithEntities(todoLists, calendars []string) *HASyncService {
	s.todoLists, s.calendars = append([]string(nil), todoLists...), append([]string(nil), calendars...)
	return s
}

// NewHASyncService wires the sync. events may be nil, which disables the calendar half.
func NewHASyncService(creds HACredentials, tasks repositories.TaskRepository, taskSvc *TaskService, events HAEventStore, repo repositories.HASyncRepository) *HASyncService {
	return &HASyncService{
		creds: creds, tasks: tasks, taskSvc: taskSvc, events: events, repo: repo,
		newClient: func(baseURL, token string) (HAClient, error) { return homeassistant.New(baseURL, token) },
		now:       time.Now,
		logger:    slog.Default(),
	}
}

// RunOnce syncs tasks, then the calendar. It does nothing (Skipped) when the Home Assistant
// connector is not configured. A failing list or calendar is reported and the others still run.
func (s *HASyncService) RunOnce(ctx context.Context) (*HASyncReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := &HASyncReport{Counts: map[string]int{}}
	cfg, secrets, err := s.creds.Credentials(ctx, "homeassistant")
	if errors.Is(err, ErrNotConfigured) {
		rep.Skipped = true
		return rep, nil
	}
	if err != nil {
		return rep, fmt.Errorf("home assistant credentials: %w", err)
	}
	c, err := s.newClient(cfg["url"], secrets["token"])
	if err != nil {
		return rep, fmt.Errorf("home assistant client: %w", err)
	}
	s.syncTasks(ctx, c, rep)
	if s.events != nil {
		s.syncCalendar(ctx, c, rep)
	}
	return rep, nil
}

// Run syncs every interval until ctx ends. A tick does nothing while the Home Assistant connector
// is not configured, so configuring it later in the UI starts the sync without a restart.
func (s *HASyncService) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *HASyncService) tick(ctx context.Context) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	rep, err := s.RunOnce(cctx)
	switch {
	case err != nil:
		s.logger.WarnContext(ctx, "home assistant sync failed", "error", err)
	case rep.Skipped:
	default:
		for _, e := range rep.Errors {
			s.logger.WarnContext(ctx, "home assistant sync item failed", "error", e)
		}
		if len(rep.Counts) > 0 {
			s.logger.InfoContext(ctx, "home assistant sync", "counts", rep.Counts)
		}
	}
}

// Marked returns the items that were deleted on one side and are waiting for the owner: state
// kb_deleted (removed in kbase, still in Home Assistant) or ha_deleted (the other way round).
func (s *HASyncService) Marked(ctx context.Context) ([]*domain.HASyncItem, error) {
	var out []*domain.HASyncItem
	for _, kind := range []string{domain.HASyncTask, domain.HASyncEvent} {
		rows, err := s.repo.List(ctx, kind)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.State != domain.HASyncSynced {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// Resolve forgets the mapping of a marked item so the next run links or recreates it: a kbase
// item deleted in Home Assistant is created there again, an item deleted in kbase and later
// removed from Home Assistant by hand disappears with its mapping.
func (s *HASyncService) Resolve(ctx context.Context, kind, kbID string) error {
	rows, err := s.repo.List(ctx, kind)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.KBID == kbID {
			if r.State == domain.HASyncSynced {
				return invalid("item %s is not marked as deleted", kbID)
			}
			return s.repo.Delete(ctx, kind, kbID)
		}
	}
	return fmt.Errorf("%w: sync item %q", domain.ErrNotFound, kbID)
}

func (s *HASyncService) mark(ctx context.Context, rep *HASyncReport, kind string, sn *domain.HASyncItem, a SyncAction) {
	rep.inc(kind, a)
	sn.State = domain.HASyncKBDeleted
	sn.Note = "removed in kbase; the Home Assistant item was kept"
	if a == ActMarkHADeleted {
		sn.State = domain.HASyncHADeleted
		sn.Note = "removed in Home Assistant; the kbase item was kept"
	}
	sn.LastSyncedAt = s.now().UTC()
	s.logger.WarnContext(ctx, "home assistant sync: deletion not propagated", "kind", kind, "kb_id", sn.KBID, "state", sn.State)
	if err := s.repo.Save(ctx, sn); err != nil {
		rep.fail("%s %s: save mark: %v", kind, sn.KBID, err)
	}
}

func (s *HASyncService) drop(ctx context.Context, rep *HASyncReport, kind string, sn *domain.HASyncItem) {
	rep.inc(kind, ActDropMapping)
	if err := s.repo.Delete(ctx, kind, sn.KBID); err != nil {
		rep.fail("%s %s: drop mapping: %v", kind, sn.KBID, err)
	}
}

// ---- tasks <-> todo lists ------------------------------------------------

func (s *HASyncService) syncTasks(ctx context.Context, c HAClient, rep *HASyncReport) {
	tasks, err := s.tasks.List(ctx, repositories.TaskFilter{})
	if err != nil {
		rep.fail("list tasks: %v", err)
		return
	}
	snaps, err := s.repo.List(ctx, domain.HASyncTask)
	if err != nil {
		rep.fail("list task mappings: %v", err)
		return
	}
	entities := map[string]bool{}
	for _, e := range s.todoLists {
		entities[e] = true
	}
	for _, t := range tasks {
		if t.HAList != "" {
			entities[t.HAList] = true
		}
	}
	for _, sn := range snaps {
		entities[sn.HAEntity] = true
	}
	names := make([]string, 0, len(entities))
	for e := range entities {
		names = append(names, e)
	}
	sort.Strings(names)
	for _, e := range names {
		s.syncTodoList(ctx, c, e, tasks, snaps, rep)
	}
}

func (s *HASyncService) syncTodoList(ctx context.Context, c HAClient, entity string, tasks []*domain.Task, snaps []*domain.HASyncItem, rep *HASyncReport) {
	items, err := c.TodoItems(ctx, entity)
	if err != nil {
		// Without the list nothing can be said about deletions, so nothing is changed.
		rep.fail("todo list %s: %v", entity, err)
		return
	}
	haByUID := make(map[string]homeassistant.TodoItem, len(items))
	for _, it := range items {
		haByUID[it.UID] = it
	}
	taskByID := make(map[string]*domain.Task, len(tasks))
	for _, t := range tasks {
		taskByID[t.ID] = t
	}
	mapped := make(map[string]bool, len(snaps))
	for _, sn := range snaps {
		mapped[sn.KBID] = true
	}
	usedUID := map[string]bool{}
	now := s.now().UTC()

	// 1. items that were synced before.
	for _, sn := range snaps {
		if sn.HAEntity != entity {
			continue
		}
		usedUID[sn.HAUID] = true
		t := taskByID[sn.KBID]
		if t != nil && t.HAList != entity {
			// Unflagged or moved to another list: stop syncing, touch nothing in Home Assistant.
			rep.inc(domain.HASyncTask, ActDropMapping)
			if err := s.repo.Delete(ctx, domain.HASyncTask, sn.KBID); err != nil {
				rep.fail("task %s: unlink: %v", sn.KBID, err)
			}
			continue
		}
		it, haOK := haByUID[sn.HAUID]
		s.applyTask(ctx, c, entity, t, it, haOK, sn, rep, now)
	}
	// 2. flagged tasks without a mapping: link to an identical item or create it in Home Assistant.
	for _, t := range tasks {
		if t.HAList != entity || mapped[t.ID] {
			continue
		}
		var it homeassistant.TodoItem
		haOK := false
		for _, cand := range items {
			if !usedUID[cand.UID] && strings.EqualFold(strings.TrimSpace(cand.Summary), strings.TrimSpace(t.Title)) {
				it, haOK = cand, true
				usedUID[cand.UID] = true
				break
			}
		}
		sn := &domain.HASyncItem{Kind: domain.HASyncTask, KBID: t.ID, HAEntity: entity, HAUID: it.UID}
		var snap *domain.HASyncItem
		if haOK {
			snap = nil // never synced: Reconcile decides between adopt and conflict
		}
		s.applyTaskNew(ctx, c, entity, t, it, haOK, snap, sn, rep, now)
	}
	// 3. Home Assistant items kbase does not know yet.
	for _, it := range items {
		if usedUID[it.UID] {
			continue
		}
		s.createTaskFromHA(ctx, entity, it, rep, now)
	}
}

func taskSide(t *domain.Task) SyncSide {
	if t == nil {
		return SyncSide{}
	}
	return SyncSide{Present: true, Hash: taskHash(t), At: t.UpdatedAt}
}

func todoSide(it homeassistant.TodoItem, ok bool, now time.Time) SyncSide {
	if !ok {
		return SyncSide{}
	}
	return SyncSide{Present: true, Hash: todoItemHash(it), At: now}
}

// applyTask handles a task that has a snapshot.
func (s *HASyncService) applyTask(ctx context.Context, c HAClient, entity string, t *domain.Task, it homeassistant.TodoItem, haOK bool, sn *domain.HASyncItem, rep *HASyncReport, now time.Time) {
	act := Reconcile(taskSide(t), todoSide(it, haOK, now), sn)
	s.doTask(ctx, c, entity, act, t, it, sn, rep, now)
}

// applyTaskNew handles a flagged task without a mapping. snap is nil when it was matched with an
// existing item (adopt) and ignored when the item is created in Home Assistant.
func (s *HASyncService) applyTaskNew(ctx context.Context, c HAClient, entity string, t *domain.Task, it homeassistant.TodoItem, haOK bool, snap, sn *domain.HASyncItem, rep *HASyncReport, now time.Time) {
	act := Reconcile(taskSide(t), todoSide(it, haOK, now), snap)
	s.doTask(ctx, c, entity, act, t, it, sn, rep, now)
}

func (s *HASyncService) doTask(ctx context.Context, c HAClient, entity string, act SyncAction, t *domain.Task, it homeassistant.TodoItem, sn *domain.HASyncItem, rep *HASyncReport, now time.Time) {
	fail := func(what string, err error) { rep.fail("task %s: %s: %v", sn.KBID, what, err) }
	save := func(kbHash, haHash string, kbAt time.Time) {
		sn.KBHash, sn.HAHash, sn.KBUpdatedAt, sn.HAObservedAt, sn.LastSyncedAt = kbHash, haHash, kbAt, now, now
		sn.State, sn.Note = domain.HASyncSynced, ""
		if err := s.repo.Save(ctx, sn); err != nil {
			fail("save mapping", err)
		}
	}
	switch act {
	case ActNone:
	case ActDropMapping:
		s.drop(ctx, rep, domain.HASyncTask, sn)
	case ActMarkKBDeleted, ActMarkHADeleted:
		s.mark(ctx, rep, domain.HASyncTask, sn, act)
	case ActRebaseline:
		rep.inc(domain.HASyncTask, act)
		sn.HAUID = it.UID
		save(taskHash(t), todoItemHash(it), t.UpdatedAt)
	case ActCreateInHA:
		uid, err := c.AddTodoItem(ctx, entity, t.Title, t.Notes)
		if err != nil {
			fail("create in Home Assistant", err)
			return
		}
		if t.Status == domain.TaskDone {
			if err := c.UpdateTodoItem(ctx, entity, uid, homeassistant.TodoUpdate{Status: homeassistant.TodoCompleted}); err != nil {
				fail("complete in Home Assistant", err)
			}
		}
		rep.inc(domain.HASyncTask, act)
		sn.HAUID = uid
		h := taskHash(t)
		save(h, h, t.UpdatedAt)
	case ActPushToHA:
		if sn.HAUID == "" || it.UID == "" {
			fail("push", errors.New("no Home Assistant item"))
			return
		}
		status := homeassistant.TodoNeedsAction
		if t.Status == domain.TaskDone {
			status = homeassistant.TodoCompleted
		}
		title, notes := t.Title, t.Notes
		if err := c.UpdateTodoItem(ctx, entity, it.UID, homeassistant.TodoUpdate{Summary: &title, Description: &notes, Status: status}); err != nil {
			fail("push to Home Assistant", err)
			return
		}
		rep.inc(domain.HASyncTask, act)
		sn.HAUID = it.UID
		h := taskHash(t)
		save(h, h, t.UpdatedAt)
	case ActPullToKB:
		patch := TaskPatch{}
		if title := strings.TrimSpace(it.Summary); title != "" {
			patch.Title = &title
		}
		notes := it.Description
		patch.Notes = &notes
		switch {
		case it.Status == homeassistant.TodoCompleted && t.Status != domain.TaskDone:
			done := domain.TaskDone
			patch.Status = &done
		case it.Status != homeassistant.TodoCompleted && t.Status == domain.TaskDone:
			next := domain.TaskNext
			patch.Status = &next
		}
		upd, err := s.taskSvc.Update(ctx, t.ID, patch)
		if err != nil {
			fail("pull into kbase", err)
			return
		}
		rep.inc(domain.HASyncTask, act)
		sn.HAUID = it.UID
		save(taskHash(upd), todoItemHash(it), upd.UpdatedAt)
	}
}

func (s *HASyncService) createTaskFromHA(ctx context.Context, entity string, it homeassistant.TodoItem, rep *HASyncReport, now time.Time) {
	title := strings.TrimSpace(it.Summary)
	if title == "" || it.UID == "" {
		return
	}
	in := NewTask{Title: title, Notes: it.Description, HAList: entity}
	if it.Status == homeassistant.TodoCompleted {
		in.Status = domain.TaskDone
	}
	t, err := s.taskSvc.Create(ctx, in)
	if err != nil {
		rep.fail("todo %s/%s: create in kbase: %v", entity, it.UID, err)
		return
	}
	rep.inc(domain.HASyncTask, ActCreateInKB)
	sn := &domain.HASyncItem{Kind: domain.HASyncTask, KBID: t.ID, HAEntity: entity, HAUID: it.UID,
		KBHash: taskHash(t), HAHash: todoItemHash(it), KBUpdatedAt: t.UpdatedAt, HAObservedAt: now, LastSyncedAt: now, State: domain.HASyncSynced}
	if err := s.repo.Save(ctx, sn); err != nil {
		rep.fail("task %s: save mapping: %v", t.ID, err)
	}
}
