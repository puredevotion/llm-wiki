package domain

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeCompanyName(t *testing.T) {
	same := [][]string{
		{"Rabobank", "Rabobank N.V.", "RABOBANK NV", "rabobank n.v", " Rabobank  "},
		{"Vonovia SE", "Vonovia", "Vonovia Group", "vonovia se."},
		{"Siemens AG", "Siemens"},
		{"Nestlé S.A.", "Nestle SA", "nestle"},
		{"Boston Dynamics, Inc.", "Boston Dynamics Inc", "Boston Dynamics"},
		{"Figure AI Inc.", "Figure AI"},
		{"Segro plc", "SEGRO"},
		{"CTP N.V.", "CTP"},
		{"Unitree Robotics Co., Ltd.", "Unitree Robotics"},
		{"Aroundtown S.A.", "Aroundtown"},
		{"Prologis, Inc.", "Prologis"},
		{"Grosvenor Group Ltd", "Grosvenor"},
		{"Müller GmbH", "Muller", "MULLER gmbh"},
	}
	for _, group := range same {
		want := NormalizeCompanyName(group[0])
		if want == "" {
			t.Fatalf("%q normalised to empty", group[0])
		}
		for _, n := range group[1:] {
			if got := NormalizeCompanyName(n); got != want {
				t.Errorf("NormalizeCompanyName(%q) = %q, want %q (same as %q)", n, got, want, group[0])
			}
		}
	}
	cases := map[string]string{
		"Rabobank N.V.":              "rabobank",
		"Vonovia SE":                 "vonovia",
		"AT&T Inc.":                  "at t",
		"Group":                      "group", // a suffix alone is kept
		"SE":                         "se",
		"Co-op Group Ltd":            "co op",
		"":                           "",
		"  ...  ":                    "",
		"Société Générale":           "societe generale",
		"Ørsted A/S":                 "orsted a s",
		"Straße AG":                  "strasse",
		"Tesla, Inc. (NASDAQ: TSLA)": "tesla inc nasdaq tsla",
	}
	for in, want := range cases {
		if got := NormalizeCompanyName(in); got != want {
			t.Errorf("NormalizeCompanyName(%q) = %q, want %q", in, got, want)
		}
	}
	if NormalizeCompanyName("Apple") == NormalizeCompanyName("Apple Hospitality") {
		t.Error("different companies must not collapse")
	}
}

func TestCompanyIDIsDeterministic(t *testing.T) {
	a := CompanyID(NormalizeCompanyName("Rabobank N.V."))
	b := CompanyID(NormalizeCompanyName("rabobank"))
	if a != b || !strings.HasPrefix(a, "co_") || len(a) != len("co_")+16 {
		t.Fatalf("ids %q %q", a, b)
	}
	if CompanyID("vonovia") == a {
		t.Fatal("different names must give different ids")
	}
}

func TestMergeCompany(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	stored := &Company{ID: "co_1", Name: "Rabobank", NormalizedName: "rabobank", Country: "NL", Sector: "",
		Website: "https://rabobank.com", Aliases: []string{"Rabo"}, Metadata: map[string]any{"a": "1"}, CreatedAt: t0, UpdatedAt: t0}

	// Empty incoming fields never clobber stored values.
	merged, changed := MergeCompany(stored, &Company{Name: "Rabobank", Country: "", Website: ""})
	if changed || merged.Country != "NL" || merged.Website != "https://rabobank.com" {
		t.Fatalf("empty must not clobber: %+v changed=%v", merged, changed)
	}
	if merged == stored {
		t.Fatal("merge must not return the stored pointer (immutable update)")
	}

	// A new spelling becomes an alias; the display name stays.
	merged, changed = MergeCompany(stored, &Company{Name: "Rabobank N.V.", Sector: "Banking", Metadata: map[string]any{"b": "2"}})
	if !changed || merged.Name != "Rabobank" || merged.Sector != "Banking" {
		t.Fatalf("merge: %+v", merged)
	}
	if len(merged.Aliases) != 2 || merged.Aliases[1] != "Rabobank N.V." {
		t.Fatalf("aliases: %v", merged.Aliases)
	}
	if merged.Metadata["a"] != "1" || merged.Metadata["b"] != "2" {
		t.Fatalf("metadata merge: %v", merged.Metadata)
	}
	if len(stored.Aliases) != 1 || stored.Sector != "" || stored.Metadata["b"] != nil {
		t.Fatalf("stored must not be mutated: %+v", stored)
	}

	// Same alias twice (any case) is not a change.
	again, changed := MergeCompany(merged, &Company{Name: "rabobank n.v.", Aliases: []string{"RABO", ""}})
	if changed || len(again.Aliases) != 2 {
		t.Fatalf("idempotent alias: %v changed=%v", again.Aliases, changed)
	}

	// Non-empty values replace; parent is set but never to itself.
	upd, changed := MergeCompany(stored, &Company{Name: "Rabobank", Country: "Netherlands", ParentID: "co_1"})
	if !changed || upd.Country != "Netherlands" || upd.ParentID != "" {
		t.Fatalf("replace and self-parent: %+v", upd)
	}
	upd, changed = MergeCompany(stored, &Company{Name: "Rabobank", ParentID: "co_9", Description: "Dutch bank"})
	if !changed || upd.ParentID != "co_9" || upd.Description != "Dutch bank" {
		t.Fatalf("parent: %+v", upd)
	}
	if !upd.CreatedAt.Equal(t0) || upd.ID != "co_1" || upd.NormalizedName != "rabobank" {
		t.Fatalf("identity fields kept: %+v", upd)
	}
}

func TestCompanyValidate(t *testing.T) {
	ok := &Company{Name: "Rabobank", Website: "https://rabobank.com"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*Company{
		"empty":       {Name: "  "},
		"punct only":  {Name: "..."},
		"long name":   {Name: strings.Repeat("a", MaxCompanyNameLen+1)},
		"long desc":   {Name: "x", Description: strings.Repeat("a", MaxCompanyTextLen+1)},
		"bad website": {Name: "x", Website: "javascript:alert(1)"},
		"long alias":  {Name: "x", Aliases: []string{strings.Repeat("a", MaxCompanyNameLen+1)}},
		"many alias":  {Name: "x", Aliases: make([]string, MaxCompanyAliases+1)},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestEventKindValid(t *testing.T) {
	for _, k := range EventKinds() {
		if !k.Valid() {
			t.Errorf("%s must be valid", k)
		}
	}
	if EventKind("bogus").Valid() {
		t.Error("bogus kind")
	}
	bad := &DomainEvent{Payload: []byte("not json")}
	if bad.PayloadInt("x") != 0 {
		t.Error("bad payload int")
	}
}

func TestEventSummariesForFeedsAndCompanies(t *testing.T) {
	e := &DomainEvent{Type: EventFeedImported, Payload: []byte(`{"feed":"CRE Weekly","created_events":3,"updated_events":1}`)}
	if s := e.Summary("admin"); s != `admin imported feed "CRE Weekly" (3 new, 1 updated events)` {
		t.Errorf("feed summary %q", s)
	}
	c := &DomainEvent{Type: EventCompanyCreated, Payload: []byte(`{"name":"Rabobank"}`)}
	if s := c.Summary("admin"); s != `admin created company "Rabobank"` {
		t.Errorf("company created %q", s)
	}
	u := &DomainEvent{Type: EventCompanyUpdated, Payload: []byte(`{"name":"Rabobank"}`)}
	if s := u.Summary("admin"); s != `admin updated company "Rabobank"` {
		t.Errorf("company updated %q", s)
	}
	if EventNews != "news" {
		t.Error("news kind")
	}
}

func TestNormalizeText(t *testing.T) {
	if got := NormalizeText("  Café, Opening!  The  END "); got != "cafe opening the end" {
		t.Fatalf("got %q", got)
	}
}
