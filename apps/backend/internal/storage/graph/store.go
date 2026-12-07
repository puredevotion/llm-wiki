package graph

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	lb "github.com/LadybugDB/go-ladybug"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

type Store struct {
	db *lb.Database
	// writeMu serialises writes: LadybugDB allows one write transaction at a
	// time and fails (rather than waits) on a second, so the projector and
	// services writing concurrently would otherwise conflict.
	writeMu sync.Mutex
}

// identRe matches labels, relationship types and property names; they are
// interpolated into queries, so anything else is refused.
var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// cypherString escapes a value for use inside a single-quoted Cypher string.
func cypherString(s string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\r", `\r`).Replace(s)
}

// Options bound LadybugDB's resource use. Zero fields fall back to
// DefaultOptions.
type Options struct {
	BufferPoolBytes uint64
	MaxThreads      uint64
	MaxDBBytes      uint64
}

// DefaultOptions are sized for a small host (about 4GB RAM shared with other
// services). LadybugDB's own defaults claim 80% of system memory.
func DefaultOptions() Options {
	return Options{BufferPoolBytes: 128 << 20, MaxThreads: 2, MaxDBBytes: 2 << 30}
}

func systemConfig(o Options) lb.SystemConfig {
	d := DefaultOptions()
	if o.BufferPoolBytes == 0 {
		o.BufferPoolBytes = d.BufferPoolBytes
	}
	if o.MaxThreads == 0 {
		o.MaxThreads = d.MaxThreads
	}
	if o.MaxDBBytes == 0 {
		o.MaxDBBytes = d.MaxDBBytes
	}
	cfg := lb.DefaultSystemConfig()
	cfg.BufferPoolSize = o.BufferPoolBytes
	cfg.MaxNumThreads = o.MaxThreads
	cfg.MaxDbSize = o.MaxDBBytes
	return cfg
}

// NewStore opens the graph with lean default limits.
func NewStore(path string) (*Store, error) {
	return NewStoreWithOptions(path, DefaultOptions())
}

func NewStoreWithOptions(path string, opts Options) (*Store, error) {
	db, err := lb.OpenDatabase(path, systemConfig(opts))
	if err != nil {
		return nil, fmt.Errorf("failed to open ladybugdb: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	s.db.Close()
	return nil
}

func (s *Store) Migrate(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	conn, err := lb.OpenConnection(s.db)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Initial schema
	schemaQueries := []string{
		"CREATE NODE TABLE Person(id STRING, name STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Team(id STRING, name STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Organization(id STRING, name STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Topic(id STRING, name STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Project(id STRING, name STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Source(id STRING, title STRING, kind STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Zettel(id STRING, title STRING, lifecycle STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Event(id STRING, title STRING, kind STRING, PRIMARY KEY (id))",
		"CREATE REL TABLE AUTHORED_BY(FROM Source TO Person)",
		"CREATE REL TABLE RELATED_TO(FROM Source TO Topic, FROM Source TO Project, FROM Zettel TO Topic)",
		"CREATE REL TABLE DERIVED_FROM(FROM Zettel TO Source)",
		"CREATE REL TABLE MEMBER_OF(FROM Person TO Team)",
		"CREATE REL TABLE PART_OF(FROM Team TO Organization)",
		"CREATE REL TABLE REPORTS_TO(FROM Person TO Person)",
		"CREATE REL TABLE HAPPENED_DURING(FROM Event TO Project)",
		"CREATE REL TABLE INVOLVES(FROM Event TO Person)",
		"CREATE REL TABLE PRECEDES(FROM Event TO Event)",
		"CREATE REL TABLE FOLLOWS(FROM Event TO Event)",
		"CREATE REL TABLE REFERS_TO(FROM Event TO Zettel)",
		// Phase 1.5: tasks. Actors are Person nodes.
		"CREATE NODE TABLE Task(id STRING, title STRING, status STRING, PRIMARY KEY (id))",
		"CREATE REL TABLE IN_PROJECT(FROM Task TO Project)",
		"CREATE REL TABLE ASSIGNED_TO(FROM Task TO Person)",
		"CREATE REL TABLE WAITING_ON(FROM Task TO Person)",
		// Activity projection (who did what, when, to what).
		"CREATE NODE TABLE Actor(id STRING, name STRING, kind STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Action(id STRING, title STRING, type STRING, occurred_at STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Approval(id STRING, tool STRING, status STRING, PRIMARY KEY (id))",
		"CREATE REL TABLE PERFORMED(FROM Actor TO Action)",
		"CREATE REL TABLE `ON`(FROM Action TO Zettel, FROM Action TO Source, FROM Action TO Project, FROM Action TO Task, FROM Action TO Topic, FROM Action TO Person, FROM Action TO Actor, FROM Action TO Approval)",
		"CREATE REL TABLE REQUESTED_APPROVAL(FROM Action TO Approval)",
		"CREATE REL TABLE DECIDED(FROM Actor TO Approval)",
		"CREATE REL TABLE EXECUTED_AS(FROM Approval TO Action)",
		"CREATE REL TABLE CREATED(FROM Actor TO Actor)",
		// News feeds: company profiles. Everything below is additive and
		// idempotent so a graph created by an earlier release is upgraded in
		// place (IF NOT EXISTS on tables, rel pairs and properties).
		"CREATE NODE TABLE IF NOT EXISTS Company(id STRING, name STRING, country STRING, sector STRING, PRIMARY KEY (id))",
		"CREATE REL TABLE IF NOT EXISTS SUBSIDIARY_OF(FROM Company TO Company)",
		"ALTER TABLE INVOLVES ADD IF NOT EXISTS FROM Event TO Company",
		"ALTER TABLE INVOLVES ADD IF NOT EXISTS role STRING",
		"ALTER TABLE `ON` ADD IF NOT EXISTS FROM Action TO Task",
		"ALTER TABLE `ON` ADD IF NOT EXISTS FROM Action TO Company",
		// MENTIONED_IN was documented as a valid relate_event type but never had a table, so the
		// graph refused it. An event can mention a project, a company, a person, a topic, a zettel,
		// a task or another event.
		// A person (actor) works at a company. Idempotent so older graphs are upgraded in place.
		"CREATE REL TABLE IF NOT EXISTS WORKS_AT(FROM Person TO Company)",
		"CREATE REL TABLE IF NOT EXISTS MENTIONED_IN(FROM Event TO Project, FROM Event TO Company, FROM Event TO Person, FROM Event TO Topic, FROM Event TO Zettel, FROM Event TO Task, FROM Event TO Event)",
	}

	for _, q := range schemaQueries {
		err := run(conn, q)
		if err != nil {
			// Ignore if table already exists
			if !strings.Contains(err.Error(), "already exists") {
				return fmt.Errorf("failed to execute schema query %q: %w", q, err)
			}
		}
	}
	return nil
}

func (s *Store) Graph() repositories.GraphRepository {
	return &graphRepo{s}
}

type graphRepo struct{ *Store }

// run executes a statement whose result is not read and releases the result
// immediately. Leaving it to the finalizer can destroy it after the database
// is closed, which crashes the process.
func run(conn *lb.Connection, query string) error {
	res, err := conn.Query(query)
	if err != nil {
		return err
	}
	res.Close()
	return nil
}

// lit escapes v for use inside a single-quoted Cypher string literal.
func lit(v any) string {
	s := fmt.Sprint(v)
	s = strings.ReplaceAll(s, "\\", "\\\\")
	return strings.ReplaceAll(s, "'", "\\'")
}

func (r *graphRepo) UpsertNode(ctx context.Context, id, label string, properties map[string]any) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	conn, err := lb.OpenConnection(r.db)
	if err != nil {
		return err
	}
	defer conn.Close()

	if !identRe.MatchString(label) {
		return fmt.Errorf("invalid node label %q", label)
	}
	props := make([]string, 0, len(properties)+1)
	props = append(props, fmt.Sprintf("id: '%s'", cypherString(id)))
	for k, v := range properties {
		if !identRe.MatchString(k) {
			return fmt.Errorf("invalid property name %q", k)
		}
		props = append(props, fmt.Sprintf("%s: '%s'", k, cypherString(fmt.Sprint(v))))
	}
	query := fmt.Sprintf("CREATE (:%s {%s})", label, strings.Join(props, ", "))

	err = run(conn, query)
	if err != nil {
		errLower := strings.ToLower(err.Error())
		// Check for missing property error as well to improve coverage
		if strings.Contains(errLower, "cannot find property") {
			return fmt.Errorf("property not in schema: %w", err)
		}
		if strings.Contains(errLower, "primary key") && strings.Contains(errLower, "violates") {
			// Update properties if node exists
			updateProps := make([]string, 0, len(properties))
			for k, v := range properties {
				updateProps = append(updateProps, fmt.Sprintf("n.%s = '%s'", k, cypherString(fmt.Sprint(v))))
			}
			if len(updateProps) > 0 {
				updateQuery := fmt.Sprintf("MATCH (n:%s {id: '%s'}) SET %s", label, cypherString(id), strings.Join(updateProps, ", "))
				err = run(conn, updateQuery)
				return err
			}
			return nil
		}
		return fmt.Errorf("failed to upsert node %s:%s: %w", label, id, err)
	}
	return nil
}

func (r *graphRepo) CreateRelationship(ctx context.Context, fromID, fromLabel, toID, toLabel, relType string) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	conn, err := lb.OpenConnection(r.db)
	if err != nil {
		return err
	}
	defer conn.Close()

	for _, ident := range []string{fromLabel, toLabel, relType} {
		if !identRe.MatchString(ident) {
			return fmt.Errorf("invalid label or relationship type %q", ident)
		}
	}
	query := fmt.Sprintf("MATCH (a:%s {id: '%s'}), (b:%s {id: '%s'}) MERGE (a)-[:`%s`]->(b)", fromLabel, cypherString(fromID), toLabel, cypherString(toID), relType)
	err = run(conn, query)
	if err != nil {
		return fmt.Errorf("failed to create relationship %s:%s -> %s:%s [%s]: %w", fromLabel, fromID, toLabel, toID, relType, err)
	}
	return nil
}

// DeleteRelationship removes one typed edge; an edge that is not there is not an error.
func (r *graphRepo) DeleteRelationship(ctx context.Context, fromID, fromLabel, toID, toLabel, relType string) error {
	for _, ident := range []string{fromLabel, toLabel, relType} {
		if !identRe.MatchString(ident) {
			return fmt.Errorf("invalid label or relationship type %q", ident)
		}
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	conn, err := lb.OpenConnection(r.db)
	if err != nil {
		return err
	}
	defer conn.Close()
	query := fmt.Sprintf("MATCH (a:%s {id: '%s'})-[r:`%s`]->(b:%s {id: '%s'}) DELETE r", fromLabel, cypherString(fromID), relType, toLabel, cypherString(toID))
	if err := run(conn, query); err != nil {
		return fmt.Errorf("failed to delete relationship %s:%s -> %s:%s [%s]: %w", fromLabel, fromID, toLabel, toID, relType, err)
	}
	return nil
}

func (r *graphRepo) CreateRelationshipWithProps(ctx context.Context, fromID, fromLabel, toID, toLabel, relType string, props map[string]any) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	for _, ident := range []string{fromLabel, toLabel, relType} {
		if !identRe.MatchString(ident) {
			return fmt.Errorf("invalid label or relationship type %q", ident)
		}
	}
	sets := make([]string, 0, len(props))
	for k, v := range props {
		if !identRe.MatchString(k) {
			return fmt.Errorf("invalid property name %q", k)
		}
		sets = append(sets, fmt.Sprintf("r.%s = '%s'", k, cypherString(fmt.Sprint(v))))
	}
	sort.Strings(sets)
	conn, err := lb.OpenConnection(r.db)
	if err != nil {
		return err
	}
	defer conn.Close()
	query := fmt.Sprintf("MATCH (a:%s {id: '%s'}), (b:%s {id: '%s'}) MERGE (a)-[r:`%s`]->(b)", fromLabel, cypherString(fromID), toLabel, cypherString(toID), relType)
	if len(sets) > 0 {
		query += " SET " + strings.Join(sets, ", ")
	}
	if err := run(conn, query); err != nil {
		return fmt.Errorf("failed to create relationship %s:%s -> %s:%s [%s]: %w", fromLabel, fromID, toLabel, toID, relType, err)
	}
	return nil
}

func (r *graphRepo) FetchGraph(ctx context.Context) (*domain.GraphData, error) {
	conn, err := lb.OpenConnection(r.db)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	data := &domain.GraphData{
		Nodes: []domain.GraphNode{},
		Links: []domain.GraphLink{},
	}

	// 1. Fetch Nodes
	tables := []struct {
		label string
		prop  string
	}{
		{"Person", "name"},
		{"Team", "name"},
		{"Organization", "name"},
		{"Topic", "name"},
		{"Project", "name"},
		{"Source", "title"},
		{"Zettel", "title"},
		{"Event", "title"},
		{"Task", "title"},
		{"Company", "name"},
	}

	for _, t := range tables {
		query := fmt.Sprintf("MATCH (n:%s) RETURN n.id, n.%s", t.label, t.prop)
		res, err := conn.Query(query)
		if err != nil {
			continue
		}
		for res.HasNext() {
			tuple, err := res.Next()
			if err != nil {
				continue
			}
			idVal, _ := tuple.GetValue(0)
			nameVal, _ := tuple.GetValue(1)
			id, _ := idVal.(string)
			name, _ := nameVal.(string)
			
			data.Nodes = append(data.Nodes, domain.GraphNode{
				ID:    id,
				Label: t.label,
				Name:  name,
			})
		}
		res.Close()
	}

	listed := make(map[string]bool, len(data.Nodes))
	for _, n := range data.Nodes {
		listed[n.ID] = true
	}

	// 2. Fetch Relationships
	relQuery := "MATCH (a)-[r]->(b) RETURN a.id, b.id, label(r)"
	res, err := conn.Query(relQuery)
	if err == nil {
		for res.HasNext() {
			tuple, err := res.Next()
			if err != nil {
				continue
			}
			srcVal, _ := tuple.GetValue(0)
			dstVal, _ := tuple.GetValue(1)
			typeVal, _ := tuple.GetValue(2)
			src, _ := srcVal.(string)
			dst, _ := dstVal.(string)
			rType, _ := typeVal.(string)
			
			// Activity nodes (Actor, Action, Approval) are not part of the
			// visualisation: drop links that would dangle.
			if !listed[src] || !listed[dst] {
				continue
			}
			data.Links = append(data.Links, domain.GraphLink{
				Source: src,
				Target: dst,
				Type:   rType,
			})
		}
		res.Close()
	}

	return data, nil
}
