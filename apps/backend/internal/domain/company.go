package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode"
)

// Company is a company profile (a news actor). It is distinct from the
// identity Organization, which is the container for teams. NormalizedName is
// the dedup key (see NormalizeCompanyName); Name keeps the first display
// spelling seen and later spellings become Aliases. The JSON shape is the
// public REST contract.
type Company struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	NormalizedName string         `json:"normalized_name"`
	Country        string         `json:"country"`
	Sector         string         `json:"sector"`
	Website        string         `json:"website"`
	Description    string         `json:"description"`
	Aliases        []string       `json:"aliases"`
	ParentID       string         `json:"parent_id,omitempty"`
	Metadata       map[string]any `json:"metadata"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// Field limits for company profiles.
const (
	MaxCompanyNameLen  = 200
	MaxCompanyShortLen = 100 // country, sector
	MaxCompanyURLLen   = 500
	MaxCompanyTextLen  = 4000 // description
	MaxCompanyAliases  = 50
)

// legalSuffixes are trailing tokens dropped from a normalised name, so
// "Rabobank N.V." and "Rabobank" are one company. "group" is included so
// "Vonovia Group" matches "Vonovia".
var legalSuffixes = map[string]bool{
	"plc": true, "ag": true, "nv": true, "sa": true, "bv": true, "ltd": true, "limited": true,
	"inc": true, "incorporated": true, "gmbh": true, "llc": true, "se": true, "co": true,
	"corp": true, "corporation": true, "group": true, "kgaa": true,
}

// foldExtra covers letters that do not fold one-to-one.
var foldExtra = strings.NewReplacer("ß", "ss", "æ", "ae", "œ", "oe", "ø", "o", "ł", "l", "đ", "d", "þ", "th")

// NormalizeCompanyName returns the dedup key of a company name: lower case,
// common diacritics folded, dots and apostrophes removed (so "N.V." becomes
// "nv"), any other punctuation turned into a space, and trailing legal
// suffixes (plc, ag, nv, sa, bv, ltd, inc, gmbh, llc, se, co, corp, group,
// ...) dropped. A name that is only a suffix keeps it.
func NormalizeCompanyName(name string) string {
	s := foldExtra.Replace(fold(name))
	s = strings.NewReplacer(".", "", "'", "", "’", "").Replace(s)
	tokens := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for len(tokens) > 1 && legalSuffixes[tokens[len(tokens)-1]] {
		tokens = tokens[:len(tokens)-1]
	}
	return strings.Join(tokens, " ")
}

// NormalizeText lower-cases s, folds common diacritics and joins its letter
// and digit runs with single spaces ("Café, Opening!" -> "cafe opening").
func NormalizeText(s string) string {
	return strings.Join(strings.FieldsFunc(foldExtra.Replace(fold(s)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

// CompanyID is the deterministic id of a company with that normalised name.
func CompanyID(normalized string) string {
	sum := sha256.Sum256([]byte(normalized))
	return "co_" + hex.EncodeToString(sum[:])[:16]
}

// Validate checks the caller-supplied fields of a profile.
func (c *Company) Validate() error {
	name := strings.TrimSpace(c.Name)
	switch {
	case name == "":
		return fmt.Errorf("%w: company name is required", ErrInvalidInput)
	case NormalizeCompanyName(name) == "":
		return fmt.Errorf("%w: company name %q has no letters or digits", ErrInvalidInput, name)
	case len(name) > MaxCompanyNameLen:
		return fmt.Errorf("%w: company name is longer than %d characters", ErrInvalidInput, MaxCompanyNameLen)
	case len(c.Country) > MaxCompanyShortLen || len(c.Sector) > MaxCompanyShortLen:
		return fmt.Errorf("%w: country and sector are limited to %d characters", ErrInvalidInput, MaxCompanyShortLen)
	case len(c.Website) > MaxCompanyURLLen:
		return fmt.Errorf("%w: website is longer than %d characters", ErrInvalidInput, MaxCompanyURLLen)
	case len(c.Description) > MaxCompanyTextLen:
		return fmt.Errorf("%w: description is longer than %d characters", ErrInvalidInput, MaxCompanyTextLen)
	case len(c.Aliases) > MaxCompanyAliases:
		return fmt.Errorf("%w: at most %d aliases", ErrInvalidInput, MaxCompanyAliases)
	}
	if w := strings.ToLower(strings.TrimSpace(c.Website)); w != "" && !strings.HasPrefix(w, "http://") && !strings.HasPrefix(w, "https://") {
		return fmt.Errorf("%w: website must be an http(s) URL", ErrInvalidInput)
	}
	for _, a := range c.Aliases {
		if len(a) > MaxCompanyNameLen {
			return fmt.Errorf("%w: alias is longer than %d characters", ErrInvalidInput, MaxCompanyNameLen)
		}
	}
	return nil
}

// CloneCompany returns a deep copy.
func CloneCompany(c *Company) *Company {
	out := *c
	out.Aliases = append([]string{}, c.Aliases...)
	out.Metadata = make(map[string]any, len(c.Metadata))
	for k, v := range c.Metadata {
		out.Metadata[k] = v
	}
	return &out
}

func hasAliasFold(c *Company, name string) bool {
	if strings.EqualFold(c.Name, name) {
		return true
	}
	for _, a := range c.Aliases {
		if strings.EqualFold(a, name) {
			return true
		}
	}
	return false
}

// MergeCompany merges the non-empty fields of in into a copy of stored and
// reports whether anything changed. Empty incoming values never clobber
// stored ones; non-empty ones replace them. The display name, id, normalised
// name and creation time stay; another spelling of the name and new aliases
// are added to Aliases (case-insensitively deduplicated). A parent equal to
// the company itself is ignored. stored is not modified.
func MergeCompany(stored, in *Company) (*Company, bool) {
	out := CloneCompany(stored)
	changed := false
	set := func(dst *string, v string) {
		v = strings.TrimSpace(v)
		if v != "" && v != *dst {
			*dst, changed = v, true
		}
	}
	set(&out.Country, in.Country)
	set(&out.Sector, in.Sector)
	set(&out.Website, in.Website)
	set(&out.Description, in.Description)
	if in.ParentID != out.ID {
		set(&out.ParentID, in.ParentID)
	}
	for _, a := range append([]string{in.Name}, in.Aliases...) {
		a = strings.TrimSpace(a)
		if a != "" && !hasAliasFold(out, a) && len(out.Aliases) < MaxCompanyAliases {
			out.Aliases, changed = append(out.Aliases, a), true
		}
	}
	for k, v := range in.Metadata {
		if cur, ok := out.Metadata[k]; !ok || !reflect.DeepEqual(cur, v) {
			out.Metadata[k], changed = v, true
		}
	}
	return out, changed
}

// EventLink connects a timeline event to an entity (a company or a project)
// with an optional role, and carries the event time for newest-first lists.
type EventLink struct {
	EventID    string
	EntityID   string
	Role       string
	OccurredAt time.Time
}
