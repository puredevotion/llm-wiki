package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// Feed import limits (per request). See docs/architecture/feeds.md.
const (
	MaxFeedEvents         = 500
	MaxFeedCompanies      = 1000
	MaxFeedEventCompanies = 50
	maxFeedNameLen        = 200
	maxFeedTitleLen       = 500
	maxFeedSummaryLen     = 10000
	maxFeedShortLen       = 100 // category, area, role
	maxFeedURLLen         = 2000
	maxFeedSourceLen      = 200 // source_name, external_id
	feedDateLayout        = "2006-01-02"
)

// FeedPayload is the news feed import body (REST and MCP). The JSON shape is
// the public contract documented in docs/architecture/feeds.md.
type FeedPayload struct {
	Feed      string        `json:"feed" jsonschema:"feed (report) name; the events go into the project with this name, created when missing"`
	Window    FeedWindow    `json:"window" jsonschema:"the period the report covers"`
	Events    []FeedEvent   `json:"events,omitempty" jsonschema:"news items, at most 500"`
	Companies []FeedCompany `json:"companies,omitempty" jsonschema:"company profiles, at most 1000"`
}

// FeedWindow is the period a report covers (YYYY-MM-DD, inclusive).
type FeedWindow struct {
	Start string `json:"start" jsonschema:"first day covered, YYYY-MM-DD"`
	End   string `json:"end" jsonschema:"last day covered, YYYY-MM-DD"`
}

// FeedEvent is one news item.
type FeedEvent struct {
	Title      string             `json:"title" jsonschema:"what happened, one line"`
	OccurredAt string             `json:"occurred_at" jsonschema:"when: YYYY-MM-DD or RFC3339"`
	Summary    string             `json:"summary,omitempty" jsonschema:"a few sentences; stored as the event body"`
	Category   string             `json:"category,omitempty" jsonschema:"optional category, for example Deal or Funding"`
	Area       string             `json:"area,omitempty" jsonschema:"optional region or market"`
	Companies  []FeedEventCompany `json:"companies,omitempty" jsonschema:"companies involved and their role"`
	SourceURL  string             `json:"source_url,omitempty" jsonschema:"optional http(s) link to the source"`
	SourceName string             `json:"source_name,omitempty" jsonschema:"optional publication name"`
	ExternalID string             `json:"external_id,omitempty" jsonschema:"optional stable id from the source; when set it alone (with the feed) identifies the event"`
}

// FeedEventCompany names a company involved in an event.
type FeedEventCompany struct {
	Name string `json:"name" jsonschema:"company name"`
	Role string `json:"role,omitempty" jsonschema:"optional role, for example buyer, seller, lender"`
}

// FeedCompany is a company profile in a feed.
type FeedCompany struct {
	Name        string `json:"name" jsonschema:"company name"`
	Country     string `json:"country,omitempty" jsonschema:"optional country"`
	Sector      string `json:"sector,omitempty" jsonschema:"optional sector"`
	Website     string `json:"website,omitempty" jsonschema:"optional http(s) URL"`
	Description string `json:"description,omitempty" jsonschema:"optional short description"`
	Parent      string `json:"parent,omitempty" jsonschema:"optional parent company name"`
}

// FeedItemError reports one rejected item without aborting the batch.
type FeedItemError struct {
	Item    string `json:"item" jsonschema:"event or company"`
	Index   int    `json:"index" jsonschema:"zero-based index in the events or companies array"`
	Message string `json:"message" jsonschema:"why the item was rejected"`
}

// FeedImportResult counts what an import did.
type FeedImportResult struct {
	CreatedEvents    int             `json:"created_events" jsonschema:"news events created"`
	UpdatedEvents    int             `json:"updated_events" jsonschema:"news events whose content changed"`
	UnchangedEvents  int             `json:"unchanged_events" jsonschema:"news events already stored unchanged"`
	CreatedCompanies int             `json:"created_companies" jsonschema:"company profiles created (including bare parents and companies only named in events)"`
	UpdatedCompanies int             `json:"updated_companies" jsonschema:"existing company profiles that changed"`
	ProjectID        string          `json:"project_id" jsonschema:"the feed's project"`
	Errors           []FeedItemError `json:"errors" jsonschema:"rejected items"`
}

// FeedImportService records curated news feeds as timeline events of kind
// news, linked to company profiles and to the project named after the feed.
// Imports are idempotent: event ids are deterministic (NewsEventID).
type FeedImportService struct {
	companies *CompanyService
	projects  *ProjectService
	timeline  repositories.TimelineRepository
	links     repositories.EventLinkRepository
	ops       repositories.OperationRepository
	graph     repositories.GraphRepository
	opts      taskOptions
}

// NewFeedImportService wires the service. ops (sync log) and graph may be nil.
func NewFeedImportService(companies *CompanyService, projects *ProjectService, timeline repositories.TimelineRepository,
	links repositories.EventLinkRepository, ops repositories.OperationRepository, graph repositories.GraphRepository, opts ...TaskOption) *FeedImportService {
	return &FeedImportService{companies: companies, projects: projects, timeline: timeline, links: links, ops: ops, graph: graph, opts: applyTaskOptions(opts)}
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:16]
}

func normalizeFeedText(s string) string {
	return domain.NormalizeText(s)
}

// NewsEventID is the deterministic id of a news event: evt_ plus the first
// 16 hex characters of sha256("ext|feed|external_id") when an external id is
// given, else of sha256("feed|YYYY-MM-DD|title"), where feed and title are
// lower-cased, diacritics-folded and stripped of punctuation.
func NewsEventID(feed string, occurred time.Time, title, externalID string) string {
	f := normalizeFeedText(feed)
	if ext := strings.TrimSpace(externalID); ext != "" {
		return "evt_" + shortHash("ext|"+f+"|"+ext)
	}
	return "evt_" + shortHash(f+"|"+occurred.UTC().Format(feedDateLayout)+"|"+normalizeFeedText(title))
}

func parseFeedDate(field, v string) (time.Time, error) {
	t, err := time.Parse(feedDateLayout, strings.TrimSpace(v))
	if err != nil {
		return time.Time{}, invalid("%s must be YYYY-MM-DD, got %q", field, v)
	}
	return t, nil
}

// parseFeedTime accepts YYYY-MM-DD (midnight UTC) or RFC3339 (kept in UTC).
func parseFeedTime(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	if t, err := time.Parse(feedDateLayout, v); err == nil {
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, fmt.Errorf("occurred_at must be YYYY-MM-DD or RFC3339, got %q", v)
	}
	return t.UTC(), nil
}

// RejectCredentialKeys refuses a JSON document with a credential-looking key
// (token, secret, password, authorization, api key, credential) at any depth.
// Values are not inspected.
func RejectCredentialKeys(raw []byte) error {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&v); err != nil {
		return invalid("body is not valid JSON")
	}
	var bad []string
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, v := range t {
				if sensitiveKey.MatchString(k) {
					bad = append(bad, k)
				}
				walk(v)
			}
		case []any:
			for _, v := range t {
				walk(v)
			}
		}
	}
	walk(v)
	if len(bad) > 0 {
		sort.Strings(bad)
		return invalid("payload contains credential-looking keys (%s); remove them", strings.Join(bad, ", "))
	}
	return nil
}

// DecodeFeedPayload parses an import body after refusing credential-looking
// keys. Unknown fields are ignored.
func DecodeFeedPayload(raw []byte) (FeedPayload, error) {
	var p FeedPayload
	if err := RejectCredentialKeys(raw); err != nil {
		return p, err
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, invalid("payload does not match the feed schema: %v", err)
	}
	return p, nil
}

func (s *FeedImportService) validate(p *FeedPayload) error {
	p.Feed = strings.TrimSpace(p.Feed)
	switch {
	case p.Feed == "":
		return invalid("feed is required")
	case len(p.Feed) > maxFeedNameLen:
		return invalid("feed is longer than %d characters", maxFeedNameLen)
	case len(p.Events) > MaxFeedEvents:
		return invalid("at most %d events per request", MaxFeedEvents)
	case len(p.Companies) > MaxFeedCompanies:
		return invalid("at most %d companies per request", MaxFeedCompanies)
	}
	start, err := parseFeedDate("window.start", p.Window.Start)
	if err != nil {
		return err
	}
	end, err := parseFeedDate("window.end", p.Window.End)
	if err != nil {
		return err
	}
	if end.Before(start) {
		return invalid("window.end is before window.start")
	}
	return nil
}

// project finds the feed's project (deterministic id, else an existing
// project with the same name, case-insensitive) or creates it.
func (s *FeedImportService) project(ctx context.Context, feed string) (*domain.Project, error) {
	id := "proj_feed_" + shortHash(normalizeFeedText(feed))
	p, err := s.projects.Get(ctx, id)
	if err == nil {
		return p, nil
	}
	if !isNotFound(err) {
		return nil, err
	}
	list, err := s.projects.List(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		if strings.EqualFold(strings.TrimSpace(p.Name), feed) {
			return p, nil
		}
	}
	p, err = s.projects.Create(ctx, NewProject{ID: id, Name: feed, Status: domain.ProjectActive, Description: "Imported news feed",
		Metadata: map[string]any{"source": "feed"}})
	if errors.Is(err, domain.ErrConflict) {
		return s.projects.Get(ctx, id)
	}
	return p, err
}

// companyTally counts each touched profile once: created wins over updated.
type companyTally map[string]repositories.UpsertOutcome

func (t companyTally) add(changes []CompanyChange) {
	for _, c := range changes {
		switch {
		case t[c.ID] == repositories.UpsertCreated:
		case c.Outcome == repositories.UpsertCreated, c.Outcome == repositories.UpsertUpdated:
			t[c.ID] = c.Outcome
		case t[c.ID] == "":
			t[c.ID] = c.Outcome
		}
	}
}

// Import records the payload. Request-level problems (missing feed, bad
// window, too many items) fail with domain.ErrInvalidInput and import
// nothing; item-level problems are reported in Errors and the rest of the
// batch continues.
func (s *FeedImportService) Import(ctx context.Context, p FeedPayload) (*FeedImportResult, error) {
	if err := s.validate(&p); err != nil {
		return nil, err
	}
	proj, err := s.project(ctx, p.Feed)
	if err != nil {
		return nil, fmt.Errorf("feed project: %w", err)
	}
	res := &FeedImportResult{ProjectID: proj.ID, Errors: []FeedItemError{}}
	tally := companyTally{}
	merged, itemErrs := mergeFeedCompanies(p.Companies)
	res.Errors = append(res.Errors, itemErrs...)
	for _, m := range merged {
		_, changes, err := s.companies.Upsert(ctx, m.input)
		if err != nil {
			res.Errors = append(res.Errors, FeedItemError{Item: "company", Index: m.index, Message: err.Error()})
			continue
		}
		tally.add(changes)
	}
	for i, ev := range p.Events {
		outcome, err := s.importEvent(ctx, p.Feed, proj, ev, tally)
		if err != nil {
			res.Errors = append(res.Errors, FeedItemError{Item: "event", Index: i, Message: err.Error()})
			continue
		}
		switch outcome {
		case repositories.UpsertCreated:
			res.CreatedEvents++
		case repositories.UpsertUpdated:
			res.UpdatedEvents++
		default:
			res.UnchangedEvents++
		}
	}
	for _, o := range tally {
		switch o {
		case repositories.UpsertCreated:
			res.CreatedCompanies++
		case repositories.UpsertUpdated:
			res.UpdatedCompanies++
		}
	}
	now := s.opts.now().UTC()
	err = s.opts.atomically(ctx, func(ctx context.Context) error {
		return s.opts.emit(ctx, domain.EventFeedImported, "project", proj.ID, now, map[string]any{
			"feed": p.Feed, "project_id": proj.ID, "window_start": p.Window.Start, "window_end": p.Window.End,
			"created_events": res.CreatedEvents, "updated_events": res.UpdatedEvents, "unchanged_events": res.UnchangedEvents,
			"created_companies": res.CreatedCompanies, "updated_companies": res.UpdatedCompanies, "errors": len(res.Errors),
		})
	})
	if err != nil {
		return nil, fmt.Errorf("record feed.imported: %w", err)
	}
	return res, nil
}

type mergedCompany struct {
	index int // first index in the payload
	input CompanyInput
}

// mergeFeedCompanies validates each company and folds spellings of the same
// company (same normalised name) into one upsert, in payload order: later
// non-empty fields win and other spellings become aliases. Upserting the
// merged profile once keeps a re-import of the same file unchanged even when
// its spellings disagree.
func mergeFeedCompanies(in []FeedCompany) ([]*mergedCompany, []FeedItemError) {
	var out []*mergedCompany
	var errs []FeedItemError
	byName := map[string]*mergedCompany{}
	for i, c := range in {
		dc := &domain.Company{Name: c.Name, Country: c.Country, Sector: c.Sector, Website: c.Website, Description: c.Description}
		if err := dc.Validate(); err != nil {
			errs = append(errs, FeedItemError{Item: "company", Index: i, Message: err.Error()})
			continue
		}
		if len(strings.TrimSpace(c.Parent)) > domain.MaxCompanyNameLen {
			errs = append(errs, FeedItemError{Item: "company", Index: i, Message: invalid("parent name is longer than %d characters", domain.MaxCompanyNameLen).Error()})
			continue
		}
		key := domain.NormalizeCompanyName(c.Name)
		m, ok := byName[key]
		if !ok {
			m = &mergedCompany{index: i, input: CompanyInput{Name: strings.TrimSpace(c.Name)}}
			byName[key] = m
			out = append(out, m)
		} else if name := strings.TrimSpace(c.Name); !strings.EqualFold(name, m.input.Name) {
			m.input.Aliases = append(m.input.Aliases, name)
		}
		for _, f := range []struct {
			dst *string
			v   string
		}{
			{&m.input.Country, c.Country}, {&m.input.Sector, c.Sector}, {&m.input.Website, c.Website},
			{&m.input.Description, c.Description}, {&m.input.Parent, c.Parent},
		} {
			if v := strings.TrimSpace(f.v); v != "" {
				*f.dst = v
			}
		}
	}
	return out, errs
}

func validateFeedEvent(ev FeedEvent) error {
	title := strings.TrimSpace(ev.Title)
	switch {
	case title == "":
		return errors.New("title is required")
	case len(title) > maxFeedTitleLen:
		return fmt.Errorf("title is longer than %d characters", maxFeedTitleLen)
	case len(ev.Summary) > maxFeedSummaryLen:
		return fmt.Errorf("summary is longer than %d characters", maxFeedSummaryLen)
	case len(ev.Category) > maxFeedShortLen || len(ev.Area) > maxFeedShortLen:
		return fmt.Errorf("category and area are limited to %d characters", maxFeedShortLen)
	case len(ev.SourceURL) > maxFeedURLLen:
		return fmt.Errorf("source_url is longer than %d characters", maxFeedURLLen)
	case len(ev.SourceName) > maxFeedSourceLen || len(ev.ExternalID) > maxFeedSourceLen:
		return fmt.Errorf("source_name and external_id are limited to %d characters", maxFeedSourceLen)
	case len(ev.Companies) > MaxFeedEventCompanies:
		return fmt.Errorf("at most %d companies per event", MaxFeedEventCompanies)
	}
	if u := strings.ToLower(strings.TrimSpace(ev.SourceURL)); u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return errors.New("source_url must be an http(s) URL")
	}
	for j, c := range ev.Companies {
		if strings.TrimSpace(c.Name) == "" {
			return fmt.Errorf("companies[%d].name is required", j)
		}
		if len(c.Role) > maxFeedShortLen {
			return fmt.Errorf("companies[%d].role is longer than %d characters", j, maxFeedShortLen)
		}
	}
	return nil
}

type eventCompany struct {
	id, name, role string
}

func sameEvent(a, b *domain.Event) bool {
	if a.Kind != b.Kind || a.Title != b.Title || a.Body != b.Body || (a.OccurredAt == nil) != (b.OccurredAt == nil) ||
		(a.OccurredAt != nil && !a.OccurredAt.Equal(*b.OccurredAt)) {
		return false
	}
	ma, _ := json.Marshal(a.Metadata)
	mb, _ := json.Marshal(b.Metadata)
	return bytes.Equal(ma, mb)
}

func (s *FeedImportService) importEvent(ctx context.Context, feed string, proj *domain.Project, ev FeedEvent, tally companyTally) (repositories.UpsertOutcome, error) {
	if err := validateFeedEvent(ev); err != nil {
		return "", err
	}
	occurred, err := parseFeedTime(ev.OccurredAt)
	if err != nil {
		return "", err
	}
	title := strings.TrimSpace(ev.Title)
	var involved []eventCompany
	seen := map[string]int{}
	for _, ref := range ev.Companies {
		c, changes, err := s.companies.Upsert(ctx, CompanyInput{Name: ref.Name})
		if err != nil {
			return "", fmt.Errorf("company %q: %w", ref.Name, err)
		}
		tally.add(changes)
		role := strings.TrimSpace(ref.Role)
		if i, dup := seen[c.ID]; dup {
			if involved[i].role == "" {
				involved[i].role = role
			}
			continue
		}
		seen[c.ID] = len(involved)
		involved = append(involved, eventCompany{id: c.ID, name: c.Name, role: role})
	}
	cos := make([]map[string]any, 0, len(involved))
	for _, c := range involved {
		cos = append(cos, map[string]any{"id": c.id, "name": c.name, "role": c.role})
	}
	meta := map[string]any{"category": strings.TrimSpace(ev.Category), "area": strings.TrimSpace(ev.Area),
		"source_url": strings.TrimSpace(ev.SourceURL), "source_name": strings.TrimSpace(ev.SourceName),
		"feed": feed, "project_id": proj.ID, "companies": cos}
	if ext := strings.TrimSpace(ev.ExternalID); ext != "" {
		meta["external_id"] = ext
	}
	e := &domain.Event{ID: NewsEventID(feed, occurred, title, ev.ExternalID), Kind: domain.EventNews, Title: title,
		Body: strings.TrimSpace(ev.Summary), OccurredAt: &occurred, RecordedAt: s.opts.now().UTC(), Metadata: meta}
	existing, err := s.timeline.FindByID(ctx, e.ID)
	if err != nil {
		return "", fmt.Errorf("load event: %w", err)
	}
	outcome := repositories.UpsertCreated
	if existing != nil {
		outcome = repositories.UpsertUpdated
		e.RecordedAt = existing.RecordedAt
		if sameEvent(existing, e) {
			outcome = repositories.UpsertUnchanged
		}
	}
	if outcome != repositories.UpsertUnchanged {
		err := s.opts.atomically(ctx, func(ctx context.Context) error {
			if err := s.timeline.Save(ctx, e); err != nil {
				return fmt.Errorf("save event: %w", err)
			}
			if err := s.links.LinkProject(ctx, domain.EventLink{EventID: e.ID, EntityID: proj.ID, OccurredAt: occurred}); err != nil {
				return fmt.Errorf("link project: %w", err)
			}
			for _, c := range involved {
				if err := s.links.LinkCompany(ctx, domain.EventLink{EventID: e.ID, EntityID: c.id, Role: c.role, OccurredAt: occurred}); err != nil {
					return fmt.Errorf("link company: %w", err)
				}
			}
			return nil
		})
		if err != nil {
			return "", err
		}
		s.logOperation(ctx, e)
	}
	s.syncGraph(ctx, e, proj, involved)
	return outcome, nil
}

// logOperation records the event in the sync log for offline clients (same
// deterministic id as TimelineService). Best-effort: the event is stored.
func (s *FeedImportService) logOperation(ctx context.Context, e *domain.Event) {
	if s.ops == nil {
		return
	}
	payload, _ := json.Marshal(e)
	now := s.opts.now().UTC()
	op := &domain.Operation{ID: "op_evt_" + e.ID, EntityKind: "event", EntityID: e.ID, OperationType: "upsert",
		Payload: payload, Status: domain.OperationApplied, CreatedAt: now, AppliedAt: &now}
	if err := s.ops.Save(ctx, op); err != nil {
		slog.WarnContext(ctx, "sync log of news event failed", "event_id", e.ID, "error", err)
	}
}

// syncGraph mirrors the event and its links, best-effort and idempotent
// (upserts and MERGE), so a re-import also repairs a rebuilt graph.
func (s *FeedImportService) syncGraph(ctx context.Context, e *domain.Event, proj *domain.Project, involved []eventCompany) {
	if s.graph == nil {
		return
	}
	warn := func(what string, err error) {
		slog.WarnContext(ctx, "graph sync of news event failed", "event_id", e.ID, "step", what, "error", err)
	}
	if err := s.graph.UpsertNode(ctx, e.ID, "Event", map[string]any{"title": e.Title, "kind": string(e.Kind)}); err != nil {
		warn("event", err)
		return
	}
	if err := s.graph.UpsertNode(ctx, proj.ID, "Project", map[string]any{"name": proj.Name}); err != nil {
		warn("project", err)
	} else if err := s.graph.CreateRelationship(ctx, e.ID, "Event", proj.ID, "Project", "HAPPENED_DURING"); err != nil {
		warn("happened_during", err)
	}
	props, withProps := s.graph.(repositories.GraphEdgeProps)
	for _, c := range involved {
		var err error
		if withProps {
			err = props.CreateRelationshipWithProps(ctx, e.ID, "Event", c.id, "Company", "INVOLVES", map[string]any{"role": c.role})
		} else {
			err = s.graph.CreateRelationship(ctx, e.ID, "Event", c.id, "Company", "INVOLVES")
		}
		if err != nil {
			warn("involves", err)
		}
	}
}

// ActorEvents returns the events linked to a person, newest first.
func (s *FeedImportService) ActorEvents(ctx context.Context, actorID string, limit int) ([]*domain.Event, error) {
	if limit <= 0 || limit > maxListSize {
		limit = defaultCompanyEvents
	}
	return loadLinkedEvents(ctx, s.timeline, func() ([]domain.EventLink, error) {
		return s.links.ActorEvents(ctx, actorID, limit)
	})
}

// ProjectEvents returns the events linked to a project, newest first.
func (s *FeedImportService) ProjectEvents(ctx context.Context, projectID string, limit int) ([]*domain.Event, error) {
	if _, err := s.projects.Get(ctx, projectID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > maxListSize {
		limit = defaultCompanyEvents
	}
	return loadLinkedEvents(ctx, s.timeline, func() ([]domain.EventLink, error) {
		return s.links.ProjectEvents(ctx, projectID, limit)
	})
}
