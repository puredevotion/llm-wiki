package services

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// ContactOutcome says what Observe did with an author.
type ContactOutcome int

const (
	// ContactSkipped: not a person to track (owner, group, broadcast, id without a phone number).
	ContactSkipped ContactOutcome = iota
	// ContactKnown: already a person, nothing to write.
	ContactKnown
	// ContactCreated: a new person was created.
	ContactCreated
	// ContactUpdated: an existing contact got a better name or another source.
	ContactUpdated
)

const (
	contactIDPrefix   = "actor_tel_"
	contactCacheTTL   = 5 * time.Minute
	contactListLimit  = 10000
	minContactDigits  = 8
	maxContactDigits  = 15
	whatsAppUserSufix = "@s.whatsapp.net"
)

// ContactCreator is satisfied by IdentityService: new people go through the same path as
// kb.manage_identity create_actor (SQL row, graph node, sync log).
type ContactCreator interface {
	CreateActor(ctx context.Context, a *domain.Actor) error
}

// ContactStats counts what the service has seen since it started. It holds no numbers.
type ContactStats struct {
	Created, Updated, Seen, Skipped, Unresolvable int64
}

// ContactService turns the authors of incoming WhatsApp and Signal messages into people.
// It uses only the sender id and display name: message text is untrusted and never read here.
//
// A person has the deterministic id actor_tel_<digits>, so one number is one person on every
// channel. A person that already exists is recognised by its id or by metadata.number; people
// created by name earlier, without a number, cannot be matched and may get a second entry
// when they write (merge them by hand).
type ContactService struct {
	actors repositories.ActorRepository
	create ContactCreator
	owner  string // digits of the owner's number
	now    func() time.Time
	log    *slog.Logger

	mu      sync.Mutex
	byID    map[string]*domain.Actor
	byDigit map[string]string // digits -> actor id
	loaded  time.Time

	created, updated, seen, skipped, unresolvable atomic.Int64
}

// NewContactService returns a service. ownerNumber is the owner's own number: it is never a contact.
func NewContactService(actors repositories.ActorRepository, create ContactCreator, ownerNumber string) *ContactService {
	return &ContactService{actors: actors, create: create, owner: digitsOf(ownerNumber), now: time.Now, log: slog.Default()}
}

// WithLogger sets the logger (counts only are logged at info level).
func (s *ContactService) WithLogger(l *slog.Logger) *ContactService {
	if l != nil {
		s.log = l
	}
	return s
}

// Stats returns the counters.
func (s *ContactService) Stats() ContactStats {
	return ContactStats{s.created.Load(), s.updated.Load(), s.seen.Load(), s.skipped.Load(), s.unresolvable.Load()}
}

func digitsOf(v string) string {
	var b strings.Builder
	for _, r := range v {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// phoneDigits extracts the phone number digits of a WhatsApp JID or an E.164 number. ok is false
// for anything that is not a phone number; unresolvable is true when it is a person id without
// a number (LID, Signal UUID) as opposed to a group or broadcast.
func phoneDigits(id string) (digits string, ok, unresolvable bool) {
	id = strings.TrimSpace(id)
	switch {
	case id == "":
		return "", false, false
	case strings.HasSuffix(id, "@g.us"), strings.HasSuffix(id, "@broadcast"), strings.HasSuffix(id, "@newsletter"), strings.HasPrefix(id, "group."):
		return "", false, false
	case strings.HasSuffix(id, "@lid"):
		return "", false, true
	case strings.HasSuffix(id, whatsAppUserSufix):
		user := strings.TrimSuffix(id, whatsAppUserSufix)
		if i := strings.IndexByte(user, ':'); i >= 0 {
			user = user[:i] // device suffix
		}
		id = user
	case strings.Contains(id, "@"):
		return "", false, false
	case !strings.HasPrefix(id, "+") && strings.Contains(id, "-"):
		return "", false, true // a Signal UUID
	}
	d := digitsOf(id)
	if len(d) < minContactDigits || len(d) > maxContactDigits {
		return "", false, false
	}
	return d, true, false
}

func sourcesOf(m map[string]any) []string {
	switch v := m["sources"].(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func hasString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// refresh reloads the known people when the cache is empty or stale. Caller holds s.mu.
func (s *ContactService) refresh(ctx context.Context) error {
	if s.byID != nil && s.now().Sub(s.loaded) < contactCacheTTL {
		return nil
	}
	list, err := s.actors.List(ctx, contactListLimit)
	if err != nil {
		return err
	}
	s.byID = make(map[string]*domain.Actor, len(list))
	s.byDigit = map[string]string{}
	for _, a := range list {
		s.index(a)
	}
	s.loaded = s.now()
	return nil
}

func (s *ContactService) index(a *domain.Actor) {
	s.byID[a.ID] = a
	if n, _ := a.Metadata["number"].(string); n != "" {
		if d := digitsOf(n); d != "" {
			s.byDigit[d] = a.ID
		}
	}
}

// Observe records the author of one message. channel is "whatsapp" or "signal"; id is a
// WhatsApp JID or an E.164 number; name is the display name the channel knows (may be empty).
func (s *ContactService) Observe(ctx context.Context, channel, id, name string) ContactOutcome {
	_, out := s.ObserveActor(ctx, channel, id, name)
	return out
}

// ObserveActor is Observe that also returns the id of the person the author is, or "" when the
// author is not a tracked person (the owner, a group, an id without a number).
func (s *ContactService) ObserveActor(ctx context.Context, channel, id, name string) (string, ContactOutcome) {
	digits, ok, unresolvable := phoneDigits(id)
	if !ok || digits == s.owner {
		s.skipped.Add(1)
		if unresolvable {
			s.unresolvable.Add(1)
			s.log.Debug("contact without a phone number skipped", "channel", channel)
		}
		return "", ContactSkipped
	}
	s.seen.Add(1)
	number := "+" + digits
	name = strings.TrimSpace(name)

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(ctx); err != nil {
		s.log.Warn("contacts: cannot list people", "error", err)
		return "", ContactSkipped
	}
	actorID, found := s.byDigit[digits]
	if !found {
		if _, exists := s.byID[contactIDPrefix+digits]; exists {
			actorID, found = contactIDPrefix+digits, true
		}
	}
	if !found {
		a := &domain.Actor{
			ID: contactIDPrefix + digits, Kind: "person", DisplayName: number, CreatedAt: s.now(),
			Metadata: map[string]any{"number": number, "sources": []string{channel}, "first_seen": s.now().UTC().Format(time.RFC3339), "circle": ""},
		}
		if name != "" {
			a.DisplayName = name
		}
		if err := s.create.CreateActor(ctx, a); err != nil {
			s.log.Warn("contacts: cannot create person", "error", err)
			return "", ContactSkipped
		}
		s.index(a)
		s.created.Add(1)
		return a.ID, ContactCreated
	}

	cur := s.byID[actorID]
	changed := false
	next := *cur
	next.Metadata = map[string]any{}
	for k, v := range cur.Metadata {
		next.Metadata[k] = v
	}
	srcs := sourcesOf(cur.Metadata)
	// Only people this service made are touched, and only to add a source or replace a bare number.
	if strings.HasPrefix(cur.ID, contactIDPrefix) {
		if !hasString(srcs, channel) {
			next.Metadata["sources"] = append(srcs, channel)
			changed = true
		}
		bare := cur.DisplayName == "" || cur.DisplayName == number || digitsOf(cur.DisplayName) == digits && !strings.ContainsAny(cur.DisplayName, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
		if bare && name != "" && name != cur.DisplayName {
			next.DisplayName = name
			changed = true
		}
	}
	if !changed {
		return actorID, ContactKnown
	}
	if err := s.create.CreateActor(ctx, &next); err != nil {
		s.log.Warn("contacts: cannot update person", "error", err)
		return actorID, ContactKnown
	}
	s.index(&next)
	s.updated.Add(1)
	return actorID, ContactUpdated
}
