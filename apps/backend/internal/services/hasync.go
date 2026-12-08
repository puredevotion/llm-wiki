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
	"time"

	"llm-wiki/apps/backend/internal/clients/homeassistant"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// Two-way sync between kbase and Home Assistant (ADR 0004 connectors).
//
// Only flagged items sync: a task with ha_list (a todo entity) and a timeline event with
// metadata.ha_calendar (a calendar entity), and only for the entities configured with
// WithEntities; a flag naming any other entity is ignored, so nothing is ever written to a list
// or calendar the owner did not configure. Changes are detected by content hash against a snapshot
// kept per item (Home Assistant has no modified time for todo items, so the time of a change there
// is unknown). When both sides changed since the last sync kbase wins, for tasks and events alike,
// and the Home Assistant version that lost is kept in the mapping note. A deletion on one side is
// marked and surfaced, never propagated (the client interface below has no delete on purpose),
// except that a done task whose Home Assistant item is gone (ticked off and cleared) is finished:
// unflagged, with its mapping dropped. A mark is resolved by recreating, unlinking or (tasks
// removed in Home Assistant) completing.
// Unflagging an item, or moving it to another list or calendar, leaves its Home Assistant item
// alone and remembers it as unlinked, so it is never imported back as a duplicate. Adopting an
// existing item (same title) only fills fields that are empty on one side. Completed status syncs
// both ways like any other field. Recurring calendar events are skipped entirely.

// HAClient is the part of the Home Assistant client the sync uses. It deliberately offers no
// delete: removing an item on one side must never silently remove it on the other.
type HAClient interface {
	TodoItems(ctx context.Context, entity string) ([]homeassistant.TodoItem, error)
	// TodoSupportsDescription reports whether the list accepts item descriptions (the built-in
	// Shopping List does not, and rejects any call that carries one).
	TodoSupportsDescription(ctx context.Context, entity string) (bool, error)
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

// SyncSide is what the sync sees of one side of an item: whether it exists and a hash of its
// synced content.
type SyncSide struct {
	Present bool
	Hash    string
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
	ActAdopt                    // never synced, both exist and differ: fill empty fields, overwrite nothing
)

var actionNames = [...]string{"none", "create_in_ha", "create_in_kb", "push_to_ha", "pull_to_kb", "rebaseline", "mark_kb_deleted", "mark_ha_deleted", "drop_mapping", "adopt"}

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
// both sides changed to different content kbase wins (Home Assistant has no modified time, so
// there is no later change to pick). Two items that were never synced are adopted: only fields
// empty on one side are filled.
func Reconcile(kb, ha SyncSide, snap *domain.HASyncItem) SyncAction {
	if snap == nil {
		switch {
		case kb.Present && ha.Present:
			if kb.Hash == ha.Hash {
				return ActRebaseline
			}
			return ActAdopt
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
	return ActPushToHA // conflict: kbase wins
}

// isConflict reports whether both sides changed to different content since the last sync.
func isConflict(kb, ha SyncSide, snap *domain.HASyncItem) bool {
	return snap != nil && snap.State == domain.HASyncSynced && kb.Present && ha.Present &&
		kb.Hash != snap.KBHash && ha.Hash != snap.HAHash && kb.Hash != ha.Hash
}

// conflictNote records the Home Assistant version that lost a conflict; haVersion lists all of its
// synced fields (text, status, time, location), so nothing the owner changed there is lost.
func conflictNote(now time.Time, haVersion string) string {
	n := fmt.Sprintf("conflict at %s: both sides changed, kbase kept; Home Assistant had %s",
		now.UTC().Format(time.RFC3339), haVersion)
	if len(n) > 1000 {
		n = n[:1000]
	}
	return n
}

// mergeNote records a conflict that was settled per field: field came from Home Assistant, the
// rest from kbase.
func mergeNote(now time.Time, field string) string {
	return fmt.Sprintf("conflict at %s: both sides changed different fields; Home Assistant %s kept, the rest from kbase",
		now.UTC().Format(time.RFC3339), field)
}

// todoVersion describes a todo item for a conflict note.
func todoVersion(it homeassistant.TodoItem) string {
	return fmt.Sprintf("%q / %q (%s)", it.Summary, it.Description, it.Status)
}

// haChangedOnlyDone reports whether, in a conflict, Home Assistant changed only the done state and
// kbase left it alone: the item hashed with the kbase done state matches the snapshot, which
// means its title and notes are unchanged there and the kbase done state is the synced one.
func haChangedOnlyDone(t *domain.Task, it homeassistant.TodoItem, sn *domain.HASyncItem, desc bool) bool {
	kbDone := t.Status == domain.TaskDone
	haDone := it.Status == homeassistant.TodoCompleted
	return kbDone != haDone && sn.KBHash == sn.HAHash && todoHash(it.Summary, it.Description, kbDone, desc) == sn.HAHash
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

// todoHash is the hash of what a task and a todo item share: title, notes (only when the list
// supports descriptions) and done.
func todoHash(title, notes string, done, desc bool) string {
	d := "0"
	if done {
		d = "1"
	}
	if !desc {
		notes = ""
	}
	return contentHash(strings.TrimSpace(title), strings.TrimSpace(notes), d)
}

func taskHash(t *domain.Task, desc bool) string {
	return todoHash(t.Title, t.Notes, t.Status == domain.TaskDone, desc)
}

func todoItemHash(it homeassistant.TodoItem, desc bool) string {
	return todoHash(it.Summary, it.Description, it.Status == homeassistant.TodoCompleted, desc)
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
	// sem (capacity 1) serialises runs and resolves; unlike a mutex, waiting on it respects ctx.
	sem chan struct{}
	// busyWait is how long Resolve waits for a running sync before ErrHASyncBusy.
	busyWait time.Duration
	// Lists and calendars that are synced even when no kbase item is flagged for them yet, so new
	// Home Assistant items come in. Items still only sync for these or for flagged kbase items.
	todoLists, calendars []string
	warned               map[string]bool // unconfigured entities already logged (guarded by sem)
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
		sem:       make(chan struct{}, 1),
		busyWait:  3 * time.Second,
	}
}

// ErrHASyncBusy means a sync run holds the lock (it can take minutes against a slow Home
// Assistant); the caller should try again shortly.
var ErrHASyncBusy = errors.New("a Home Assistant sync run is in progress; try again shortly")

// lock takes the sync lock, or gives up when ctx ends.
func (s *HASyncService) lock(ctx context.Context) error {
	select {
	case s.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *HASyncService) unlock() { <-s.sem }

// RunOnce syncs tasks, then the calendar. It does nothing (Skipped) when the Home Assistant
// connector is not configured. A failing list or calendar is reported and the others still run.
func (s *HASyncService) RunOnce(ctx context.Context) (*HASyncReport, error) {
	rep := &HASyncReport{Counts: map[string]int{}}
	if err := s.lock(ctx); err != nil {
		return rep, err
	}
	defer s.unlock()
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
// Title is filled from the kbase item when it still exists.
func (s *HASyncService) Marked(ctx context.Context) ([]*domain.HASyncItem, error) {
	var out []*domain.HASyncItem
	for _, kind := range []string{domain.HASyncTask, domain.HASyncEvent} {
		rows, err := s.repo.List(ctx, kind)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.State != domain.HASyncSynced {
				r.Title = s.kbTitle(ctx, kind, r.KBID)
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// kbTitle is the title of a kbase item, or "" when it is gone or cannot be read.
func (s *HASyncService) kbTitle(ctx context.Context, kind, id string) string {
	switch kind {
	case domain.HASyncTask:
		if t, err := s.tasks.FindByID(ctx, id); err == nil && t != nil {
			return t.Title
		}
	case domain.HASyncEvent:
		if s.events != nil {
			if e, err := s.events.GetEvent(ctx, id); err == nil && e != nil {
				return e.Title
			}
		}
	}
	return ""
}

// How a marked item is resolved.
const (
	// ResolveRecreate forgets the mark so the next run links or recreates the item: a kbase item
	// deleted in Home Assistant is created there again, an item deleted in kbase and later removed
	// from Home Assistant by hand disappears with its mapping. It is the default.
	ResolveRecreate = "recreate"
	// ResolveUnlink keeps the two sides apart: the kbase item (if any) is unflagged and the Home
	// Assistant item (if any) is left alone and never imported again.
	ResolveUnlink = "unlink"
	// ResolveComplete is for a task removed in Home Assistant (for example ticked off and cleared
	// between two runs): the task is unflagged and marked done.
	ResolveComplete = "complete"
)

// Resolve settles a marked item as how says (ResolveRecreate when empty).
func (s *HASyncService) Resolve(ctx context.Context, kind, kbID, how string) error {
	wait, cancel := context.WithTimeout(ctx, s.busyWait)
	err := s.lock(wait)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrHASyncBusy
	}
	defer s.unlock()
	if how == "" {
		how = ResolveRecreate
	}
	if how != ResolveRecreate && how != ResolveUnlink && how != ResolveComplete {
		return invalid("resolve must be recreate, unlink or complete")
	}
	rows, err := s.repo.List(ctx, kind)
	if err != nil {
		return err
	}
	var sn *domain.HASyncItem
	for _, r := range rows {
		if r.KBID == kbID {
			sn = r
			break
		}
	}
	if sn == nil {
		return fmt.Errorf("%w: sync item %q", domain.ErrNotFound, kbID)
	}
	if sn.State == domain.HASyncSynced {
		return invalid("item %s is not marked as deleted", kbID)
	}
	switch how {
	case ResolveUnlink:
		if err := s.unflag(ctx, sn, false); err != nil {
			return err
		}
		if err := s.repo.SaveUnlinked(ctx, &domain.HASyncUnlinked{Kind: kind, HAEntity: sn.HAEntity, HAUID: sn.HAUID, KBID: sn.KBID, UnlinkedAt: s.now().UTC()}); err != nil {
			return err
		}
	case ResolveComplete:
		if kind != domain.HASyncTask || sn.State != domain.HASyncHADeleted {
			return invalid("only a task removed in Home Assistant can be resolved as complete")
		}
		if err := s.unflag(ctx, sn, true); err != nil {
			return err
		}
	}
	return s.repo.Delete(ctx, kind, kbID)
}

// unflag stops a kbase item from syncing with the entity of its mapping (and completes a task
// when done is set). An item kbase no longer has is skipped, except when it must be completed.
func (s *HASyncService) unflag(ctx context.Context, sn *domain.HASyncItem, done bool) error {
	if sn.Kind == domain.HASyncEvent {
		if s.events == nil {
			return errors.New("calendar sync is not enabled")
		}
		e, err := s.events.GetEvent(ctx, sn.KBID)
		if err != nil || e == nil || eventFlag(e) != sn.HAEntity {
			return err
		}
		upd := *e
		upd.Metadata = cloneMeta(e.Metadata)
		delete(upd.Metadata, "ha_calendar")
		return s.events.RecordEvent(ctx, &upd)
	}
	t, err := s.tasks.FindByID(ctx, sn.KBID)
	if err != nil {
		return err
	}
	if t == nil || sn.State == domain.HASyncKBDeleted {
		if done {
			return invalid("task %s is no longer in kbase", sn.KBID)
		}
		return nil
	}
	patch := TaskPatch{}
	if t.HAList == sn.HAEntity {
		empty := ""
		patch.HAList = &empty
	}
	if done && t.Status != domain.TaskDone {
		st := domain.TaskDone
		patch.Status = &st
	}
	if patch.HAList == nil && patch.Status == nil {
		return nil
	}
	_, err = s.taskSvc.Update(ctx, t.ID, patch)
	return err
}

// finishTask stops syncing a done task whose Home Assistant item is gone (ticked off and then
// cleared there): that is a finished item, not a deletion. The task is unflagged so it is not
// created in Home Assistant again, and the mapping is dropped.
func (s *HASyncService) finishTask(ctx context.Context, rep *HASyncReport, t *domain.Task, sn *domain.HASyncItem) {
	empty := ""
	if _, err := s.taskSvc.Update(ctx, t.ID, TaskPatch{HAList: &empty}); err != nil {
		rep.fail("task %s: finish: %v", t.ID, err)
		return
	}
	s.drop(ctx, rep, domain.HASyncTask, sn)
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

// unlink stops syncing an item whose kbase side was unflagged or moved: the Home Assistant item is
// left alone and remembered, so it is never imported back as a duplicate. The mapping is only
// removed once the unlinked row is stored.
// It returns the unlinked row, or nil when it could not be stored (the mapping then stays, so the
// item is neither synced nor imported until a later run succeeds).
func (s *HASyncService) unlink(ctx context.Context, rep *HASyncReport, kind string, sn *domain.HASyncItem, now time.Time) *domain.HASyncUnlinked {
	rep.inc(kind, ActDropMapping)
	u := &domain.HASyncUnlinked{Kind: kind, HAEntity: sn.HAEntity, HAUID: sn.HAUID, KBID: sn.KBID, UnlinkedAt: now}
	if err := s.repo.SaveUnlinked(ctx, u); err != nil {
		rep.fail("%s %s: unlink: %v", kind, sn.KBID, err)
		return nil
	}
	if err := s.repo.Delete(ctx, kind, sn.KBID); err != nil {
		rep.fail("%s %s: unlink: %v", kind, sn.KBID, err)
		return nil
	}
	return u
}

// allowedEntities is the set of configured entities, the only ones the sync reads or writes.
func (s *HASyncService) allowedEntities(configured []string) map[string]bool {
	out := make(map[string]bool, len(configured))
	for _, e := range configured {
		if e = strings.TrimSpace(e); e != "" {
			out[e] = true
		}
	}
	return out
}

// warnUnconfigured logs, once per entity and process, that items are flagged for an entity that
// is not configured and therefore do not sync.
func (s *HASyncService) warnUnconfigured(ctx context.Context, entity string) {
	if s.warned == nil {
		s.warned = map[string]bool{}
	}
	if s.warned[entity] {
		return
	}
	s.warned[entity] = true
	s.logger.WarnContext(ctx, "home assistant sync: items flagged for an entity that is not configured are not synced",
		"entity", entity, "hint", "add it to KBASE_HA_TODO_LISTS or KBASE_HA_CALENDARS")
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
	unlinked, err := s.repo.ListUnlinked(ctx, domain.HASyncTask)
	if err != nil {
		rep.fail("list unlinked tasks: %v", err)
		return
	}
	// Unflagged or moved tasks stop syncing first, so a moved task is created in its new list in
	// the same run. Nothing is changed in Home Assistant.
	taskByID := make(map[string]*domain.Task, len(tasks))
	for _, t := range tasks {
		taskByID[t.ID] = t
	}
	live := snaps[:0:0]
	for _, sn := range snaps {
		if t := taskByID[sn.KBID]; t != nil && t.HAList != sn.HAEntity {
			if u := s.unlink(ctx, rep, domain.HASyncTask, sn, s.now().UTC()); u != nil {
				unlinked = append(unlinked, u)
				continue
			}
		}
		live = append(live, sn)
	}
	snaps = live
	// Only configured lists are ever written: a flag naming any other entity is ignored.
	entities := s.allowedEntities(s.todoLists)
	for _, t := range tasks {
		if t.HAList != "" && !entities[t.HAList] {
			s.warnUnconfigured(ctx, t.HAList)
		}
	}
	names := make([]string, 0, len(entities))
	for e := range entities {
		names = append(names, e)
	}
	sort.Strings(names)
	for _, e := range names {
		s.syncTodoList(ctx, c, e, tasks, snaps, unlinked, rep)
	}
}

// todoList is one Home Assistant todo entity and whether it accepts item descriptions.
type todoList struct {
	entity string
	desc   bool
}

func (s *HASyncService) syncTodoList(ctx context.Context, c HAClient, entity string, tasks []*domain.Task, snaps []*domain.HASyncItem, unlinked []*domain.HASyncUnlinked, rep *HASyncReport) {
	items, err := c.TodoItems(ctx, entity)
	if err != nil {
		// Without the list nothing can be said about deletions, so nothing is changed.
		rep.fail("todo list %s: %v", entity, err)
		return
	}
	desc, err := c.TodoSupportsDescription(ctx, entity)
	if err != nil {
		rep.fail("todo list %s: features: %v", entity, err)
		return
	}
	l := todoList{entity: entity, desc: desc}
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

	// 0. unlinked items are never imported again; they are forgotten once gone from Home Assistant
	// and linked back when their task is flagged for this list again.
	relink := map[string]string{} // kbase id -> uid
	for _, u := range unlinked {
		if u.HAEntity != entity {
			continue
		}
		if _, ok := haByUID[u.HAUID]; !ok {
			if err := s.repo.DeleteUnlinked(ctx, domain.HASyncTask, entity, u.HAUID); err != nil {
				rep.fail("todo %s/%s: forget unlinked: %v", entity, u.HAUID, err)
			}
			continue
		}
		usedUID[u.HAUID] = true
		relink[u.KBID] = u.HAUID
	}

	// 1. items that were synced before.
	for _, sn := range snaps {
		if sn.HAEntity != entity {
			continue
		}
		usedUID[sn.HAUID] = true
		t := taskByID[sn.KBID]
		if t != nil && t.HAList != entity {
			continue // unflagged or moved, but the unlink could not be stored: wait for a later run
		}
		it, haOK := haByUID[sn.HAUID]
		if t != nil && !haOK && t.Status == domain.TaskDone && sn.State != domain.HASyncKBDeleted {
			s.finishTask(ctx, rep, t, sn) // done here, cleared there: finished, not deleted
			continue
		}
		note := ""
		if isConflict(taskSide(t, desc), todoSide(it, haOK, desc), sn) {
			if haChangedOnlyDone(t, it, sn, desc) {
				// Ticked off (or reopened) in Home Assistant while kbase changed the text: keep both.
				status := domain.TaskNext
				if it.Status == homeassistant.TodoCompleted {
					status = domain.TaskDone
				}
				upd, err := s.taskSvc.Update(ctx, t.ID, TaskPatch{Status: &status})
				if err != nil {
					rep.fail("task %s: merge status: %v", t.ID, err)
					continue
				}
				t = upd
				note = mergeNote(now, "status")
				s.logger.InfoContext(ctx, "home assistant sync: conflict merged per field", "kind", domain.HASyncTask, "kb_id", sn.KBID)
			} else {
				note = conflictNote(now, todoVersion(it))
				s.logger.WarnContext(ctx, "home assistant sync: conflict, kbase kept", "kind", domain.HASyncTask, "kb_id", sn.KBID)
			}
		}
		act := Reconcile(taskSide(t, desc), todoSide(it, haOK, desc), sn)
		s.doTask(ctx, c, l, act, t, it, sn, note, rep, now)
	}
	// 2. flagged tasks without a mapping: link back to their old item, adopt an item with the same
	// title, or create it in Home Assistant.
	for _, t := range tasks {
		if t.HAList != entity || mapped[t.ID] {
			continue
		}
		var it homeassistant.TodoItem
		haOK := false
		uid, relinked := relink[t.ID]
		if relinked && haByUID[uid].Status == homeassistant.TodoCompleted && t.Status != domain.TaskDone {
			// Completed there while unlinked: never reopen it for an open task. It stays unlinked
			// (never imported) and the task gets a fresh item.
			relinked = false
		}
		if relinked {
			it, haOK = haByUID[uid], true
		} else {
			for _, cand := range items {
				if usedUID[cand.UID] || !strings.EqualFold(strings.TrimSpace(cand.Summary), strings.TrimSpace(t.Title)) {
					continue
				}
				if cand.Status == homeassistant.TodoCompleted && t.Status != domain.TaskDone {
					continue // never adopt a finished item for an open task
				}
				it, haOK = cand, true
				usedUID[cand.UID] = true
				break
			}
		}
		sn := &domain.HASyncItem{Kind: domain.HASyncTask, KBID: t.ID, HAEntity: entity, HAUID: it.UID}
		// Never synced: Reconcile gets no snapshot and decides between adopt and create.
		act := Reconcile(taskSide(t, desc), todoSide(it, haOK, desc), nil)
		if s.doTask(ctx, c, l, act, t, it, sn, "", rep, now) && relinked {
			if err := s.repo.DeleteUnlinked(ctx, domain.HASyncTask, entity, uid); err != nil {
				rep.fail("task %s: relink: %v", t.ID, err)
			}
		}
	}
	// 3. Home Assistant items kbase does not know yet.
	for _, it := range items {
		if usedUID[it.UID] {
			continue
		}
		s.createTaskFromHA(ctx, l, it, rep, now)
	}
}

func taskSide(t *domain.Task, desc bool) SyncSide {
	if t == nil {
		return SyncSide{}
	}
	return SyncSide{Present: true, Hash: taskHash(t, desc)}
}

func todoSide(it homeassistant.TodoItem, ok, desc bool) SyncSide {
	if !ok {
		return SyncSide{}
	}
	return SyncSide{Present: true, Hash: todoItemHash(it, desc)}
}

// todoUpdate is the full kbase state of a task as a Home Assistant update. The description is
// only sent to lists that accept it: others reject any call that carries one.
func todoUpdate(t *domain.Task, desc bool) homeassistant.TodoUpdate {
	status := homeassistant.TodoNeedsAction
	if t.Status == domain.TaskDone {
		status = homeassistant.TodoCompleted
	}
	title := t.Title
	u := homeassistant.TodoUpdate{Summary: &title, Status: status}
	if desc {
		notes := t.Notes
		u.Description = &notes
	}
	return u
}

// doTask carries out one action. It reports whether the mapping was saved.
func (s *HASyncService) doTask(ctx context.Context, c HAClient, l todoList, act SyncAction, t *domain.Task, it homeassistant.TodoItem, sn *domain.HASyncItem, note string, rep *HASyncReport, now time.Time) bool {
	entity, desc := l.entity, l.desc
	saved := false
	fail := func(what string, err error) { rep.fail("task %s: %s: %v", sn.KBID, what, err) }
	save := func(kbHash, haHash string, kbAt time.Time) {
		sn.KBHash, sn.HAHash, sn.KBUpdatedAt, sn.HAObservedAt, sn.LastSyncedAt = kbHash, haHash, kbAt, now, now
		sn.State, sn.Note = domain.HASyncSynced, note
		if err := s.repo.Save(ctx, sn); err != nil {
			fail("save mapping", err)
			return
		}
		saved = true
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
		save(taskHash(t, desc), todoItemHash(it, desc), t.UpdatedAt)
	case ActAdopt:
		// Fill empty kbase notes from Home Assistant, then make Home Assistant match kbase; a
		// field set on both sides keeps the kbase value.
		if notes := it.Description; desc && strings.TrimSpace(t.Notes) == "" && strings.TrimSpace(notes) != "" {
			upd, err := s.taskSvc.Update(ctx, t.ID, TaskPatch{Notes: &notes})
			if err != nil {
				fail("adopt into kbase", err)
				return false
			}
			t = upd
		}
		h := taskHash(t, desc)
		if todoItemHash(it, desc) != h {
			if err := c.UpdateTodoItem(ctx, entity, it.UID, todoUpdate(t, desc)); err != nil {
				fail("adopt in Home Assistant", err)
				return false
			}
		}
		rep.inc(domain.HASyncTask, act)
		sn.HAUID = it.UID
		save(h, h, t.UpdatedAt)
	case ActCreateInHA:
		notes := ""
		if desc {
			notes = t.Notes
		}
		uid, err := c.AddTodoItem(ctx, entity, t.Title, notes)
		if err != nil {
			fail("create in Home Assistant", err)
			return false
		}
		rep.inc(domain.HASyncTask, act)
		sn.HAUID = uid
		h := taskHash(t, desc)
		if t.Status == domain.TaskDone {
			if err := c.UpdateTodoItem(ctx, entity, uid, homeassistant.TodoUpdate{Status: homeassistant.TodoCompleted}); err != nil {
				fail("complete in Home Assistant", err)
				// Record the item as it really is (open), so the next run pushes the completion
				// instead of pulling the open state over the done task.
				h = todoHash(t.Title, notes, false, desc)
			}
		}
		save(h, h, t.UpdatedAt)
	case ActPushToHA:
		if sn.HAUID == "" || it.UID == "" {
			fail("push", errors.New("no Home Assistant item"))
			return false
		}
		if err := c.UpdateTodoItem(ctx, entity, it.UID, todoUpdate(t, desc)); err != nil {
			fail("push to Home Assistant", err)
			return false
		}
		rep.inc(domain.HASyncTask, act)
		sn.HAUID = it.UID
		h := taskHash(t, desc)
		save(h, h, t.UpdatedAt)
	case ActPullToKB:
		patch := TaskPatch{}
		if title := strings.TrimSpace(it.Summary); title != "" {
			patch.Title = &title
		}
		if desc {
			notes := it.Description
			patch.Notes = &notes
		}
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
			return false
		}
		rep.inc(domain.HASyncTask, act)
		sn.HAUID = it.UID
		save(taskHash(upd, desc), todoItemHash(it, desc), upd.UpdatedAt)
	}
	return saved
}

func (s *HASyncService) createTaskFromHA(ctx context.Context, l todoList, it homeassistant.TodoItem, rep *HASyncReport, now time.Time) {
	entity := l.entity
	title := strings.TrimSpace(it.Summary)
	if title == "" || it.UID == "" {
		return
	}
	in := NewTask{Title: title, HAList: entity}
	if l.desc {
		in.Notes = it.Description
	}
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
		KBHash: taskHash(t, l.desc), HAHash: todoItemHash(it, l.desc), KBUpdatedAt: t.UpdatedAt, HAObservedAt: now, LastSyncedAt: now, State: domain.HASyncSynced}
	if err := s.repo.Save(ctx, sn); err != nil {
		rep.fail("task %s: save mapping: %v", t.ID, err)
	}
}
