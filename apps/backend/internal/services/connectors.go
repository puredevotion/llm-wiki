package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
	"llm-wiki/apps/backend/internal/secretbox"
)

var (
	ErrUnknownConnector       = errors.New("unknown connector")
	ErrConnectorReadOnly      = errors.New("connector cannot be changed here")
	ErrInvalidConnectorConfig = errors.New("invalid connector configuration")
	ErrSecretKeyMissing       = errors.New("KBASE_SECRET_KEY is not set: secrets cannot be stored")
	// ErrSecretsUnreadable means the stored secrets cannot be opened with the current
	// KBASE_SECRET_KEY (the key was rotated or lost): remove the account and add it again.
	ErrSecretsUnreadable = errors.New("stored connector secrets cannot be decrypted with the current KBASE_SECRET_KEY: remove the account and add it again")
	ErrNotConfigured     = errors.New("connector is not configured")
)

// ConnectorField describes one input of a connector's form.
type ConnectorField struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Type     string `json:"type"` // text, password, textarea
	Secret   bool   `json:"secret"`
	Required bool   `json:"required"`
	Help     string `json:"help,omitempty"`
}

// ConnectorView is what the API shows. It never carries secret values.
type ConnectorView struct {
	Kind              string            `json:"kind"`
	Label             string            `json:"label"`
	Description       string            `json:"description"`
	Status            string            `json:"status"` // not_configured, configured, ok, error, unavailable
	Updatable         bool              `json:"updatable"`
	Config            map[string]string `json:"config"`
	Fields            []ConnectorField  `json:"fields"`
	ConfiguredSecrets []string          `json:"configured_secrets"`
	LastCheckedAt     *time.Time        `json:"last_checked_at,omitempty"`
	LastError         string            `json:"last_error,omitempty"`
}

// ConnectorTester checks that stored credentials work. Errors must not contain secrets.
type ConnectorTester func(ctx context.Context, config, secrets map[string]string) error

type connectorDef struct {
	kind, label, description string
	updatable                bool
	fields                   []ConnectorField
	validate                 func(config, secrets map[string]string) error
}

var e164Re = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

// secretKeysMarker lists the stored secret keys inside Config, so listing never needs the key.
const secretKeysMarker = "_secret_keys"

var connectorDefs = []connectorDef{
	{
		kind: "gmail", label: "Gmail", updatable: true,
		description: "Read, search, draft and send mail over IMAP/SMTP with a Google app password (2-step verification required).",
		fields: []ConnectorField{
			{Key: "user", Label: "Gmail address", Type: "text", Required: true},
			{Key: "app_password", Label: "App password", Type: "password", Secret: true, Required: true, Help: "Create at myaccount.google.com/apppasswords"},
		},
	},
	{
		kind: "gcalendar", label: "Google Calendar", updatable: true,
		description: "Read and edit one calendar through a service account. Share the calendar with the service account email (Make changes to events).",
		fields: []ConnectorField{
			{Key: "calendar_id", Label: "Calendar ID", Type: "text", Required: true, Help: "Usually your Gmail address"},
			{Key: "service_account_json", Label: "Service account key (JSON)", Type: "textarea", Secret: true, Required: true},
		},
		validate: func(_, sec map[string]string) error {
			if v, ok := sec["service_account_json"]; ok && v != "" && !json.Valid([]byte(v)) {
				return errors.New("service_account_json is not valid JSON")
			}
			return nil
		},
	},
	{
		kind: "homeassistant", label: "Home Assistant", updatable: true,
		description: "Tasks and calendar sync with Home Assistant using a long-lived access token.",
		fields: []ConnectorField{
			{Key: "url", Label: "URL", Type: "text", Required: true, Help: "For example http://192.168.178.221:8123"},
			{Key: "token", Label: "Long-lived access token", Type: "password", Secret: true, Required: true},
		},
		validate: func(cfg, _ map[string]string) error {
			if u, ok := cfg["url"]; ok {
				p, err := url.Parse(u)
				if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
					return errors.New("url must be an http(s) URL")
				}
			}
			return nil
		},
	},
	{
		kind: "whatsapp", label: "WhatsApp", updatable: true,
		description: "Read and send WhatsApp messages through the Baileys bridge (unofficial; use a secondary number). Pair the number by scanning the QR code.",
		fields: []ConnectorField{
			{Key: "bridge_url", Label: "Bridge URL", Type: "text", Required: true, Help: "For example http://wa-bridge:8787"},
			{Key: "bridge_token", Label: "Bridge token", Type: "password", Secret: true, Required: true, Help: "The shared bearer token the bridge was started with (WA_BRIDGE_TOKEN)"},
		},
		validate: func(cfg, _ map[string]string) error {
			if u, ok := cfg["bridge_url"]; ok {
				p, err := url.Parse(u)
				if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
					return errors.New("bridge_url must be an http(s) URL")
				}
			}
			return nil
		},
	},
	{
		kind: "signal", label: "Signal", updatable: true,
		description: "Read and send Signal messages through the signal-cli-rest-api bridge, linked as a secondary device (QR). Unofficial: Signal may rate-limit or block it.",
		fields: []ConnectorField{
			{Key: "api_url", Label: "Bridge URL", Type: "text", Required: true, Help: "For example http://signal-bridge:8080"},
			{Key: "number", Label: "Signal number", Type: "text", Required: true, Help: "E.164, for example +31612345678"},
			{Key: "api_token", Label: "Bridge token (optional)", Type: "password", Secret: true, Help: "Only when the bridge sits behind an auth proxy"},
		},
		validate: func(cfg, _ map[string]string) error {
			p, err := url.Parse(cfg["api_url"])
			if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
				return errors.New("api_url must be an http(s) URL")
			}
			if !e164Re.MatchString(cfg["number"]) {
				return errors.New("number must be in E.164 format, for example +31612345678")
			}
			return nil
		},
	},
}

// ConnectorService manages connected accounts. Secrets are sealed with the box.
type ConnectorService struct {
	repo repositories.ConnectorRepository
	box  *secretbox.Box
	now  func() time.Time

	mu                   sync.RWMutex
	testers              map[string]ConnectorTester
	envHAURL, envHAToken string
}

// NewConnectorService returns a service. box may be nil: listing and removing still work,
// storing secrets fails with ErrSecretKeyMissing.
func NewConnectorService(repo repositories.ConnectorRepository, box *secretbox.Box) *ConnectorService {
	return &ConnectorService{repo: repo, box: box, now: time.Now, testers: map[string]ConnectorTester{}}
}

// SetTester registers the live check for a kind.
func (s *ConnectorService) SetTester(kind string, t ConnectorTester) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.testers[kind] = t
}

// WithEnvHomeAssistant sets the deployment-provided fallback (KBASE_HA_URL / KBASE_HA_TOKEN).
func (s *ConnectorService) WithEnvHomeAssistant(url, token string) *ConnectorService {
	s.envHAURL, s.envHAToken = url, token
	return s
}

// endpointKeys are the config fields naming the host a connector's secrets are sent to.
var endpointKeys = map[string]bool{"url": true, "bridge_url": true, "api_url": true}

func findDef(kind string) *connectorDef {
	for i := range connectorDefs {
		if connectorDefs[i].kind == kind {
			return &connectorDefs[i]
		}
	}
	return nil
}

func (s *ConnectorService) envHA() bool { return s.envHAURL != "" && s.envHAToken != "" }

func publicConfig(c map[string]string) (map[string]string, []string) {
	out := map[string]string{}
	var secrets []string
	for k, v := range c {
		if k == secretKeysMarker {
			if v != "" {
				secrets = strings.Split(v, ",")
			}
			continue
		}
		out[k] = v
	}
	sort.Strings(secrets)
	if secrets == nil {
		secrets = []string{}
	}
	return out, secrets
}

func (s *ConnectorService) toView(d *connectorDef, row *domain.Connector) ConnectorView {
	v := ConnectorView{Kind: d.kind, Label: d.label, Description: d.description, Updatable: d.updatable,
		Fields: d.fields, Config: map[string]string{}, ConfiguredSecrets: []string{}, Status: "not_configured"}
	if v.Fields == nil {
		v.Fields = []ConnectorField{}
	}
	if !d.updatable {
		v.Status = "unavailable"
		return v
	}
	if row != nil {
		v.Config, v.ConfiguredSecrets = publicConfig(row.Config)
		v.Status, v.LastCheckedAt, v.LastError = row.Status, row.LastCheckedAt, row.LastError
	} else if d.kind == "homeassistant" && s.envHA() {
		v.Config = map[string]string{"url": s.envHAURL}
		v.ConfiguredSecrets = []string{"token"}
		v.Status = "configured"
	}
	return v
}

// List returns every connector kind with its current state.
func (s *ConnectorService) List(ctx context.Context) ([]ConnectorView, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	byKind := map[string]*domain.Connector{}
	for _, r := range rows {
		byKind[r.Kind] = r
	}
	out := make([]ConnectorView, 0, len(connectorDefs))
	for i := range connectorDefs {
		out = append(out, s.toView(&connectorDefs[i], byKind[connectorDefs[i].kind]))
	}
	return out, nil
}

func (s *ConnectorService) loadSecrets(row *domain.Connector) (map[string]string, error) {
	if len(row.SecretsSealed) == 0 {
		return map[string]string{}, nil
	}
	if s.box == nil {
		return nil, ErrSecretKeyMissing
	}
	plain, err := s.box.Open(row.SecretsSealed)
	if err != nil {
		return nil, ErrSecretsUnreadable
	}
	m := map[string]string{}
	if err := json.Unmarshal(plain, &m); err != nil {
		return nil, ErrSecretsUnreadable
	}
	return m, nil
}

// Set stores the given values. A secret left empty keeps its stored value.
func (s *ConnectorService) Set(ctx context.Context, kind string, values map[string]string) (*ConnectorView, error) {
	d := findDef(kind)
	if d == nil {
		return nil, ErrUnknownConnector
	}
	if !d.updatable {
		return nil, ErrConnectorReadOnly
	}
	row, err := s.repo.Get(ctx, kind)
	if err != nil {
		return nil, err
	}
	cfg, secrets := map[string]string{}, map[string]string{}
	oldCfg := map[string]string{}
	if row != nil {
		pub, _ := publicConfig(row.Config)
		cfg = pub
		oldCfg, _ = publicConfig(row.Config)
		if secrets, err = s.loadSecrets(row); err != nil {
			return nil, err
		}
	}
	fields := map[string]ConnectorField{}
	for _, f := range d.fields {
		fields[f.Key] = f
	}
	for k, v := range values {
		f, ok := fields[k]
		if !ok {
			return nil, fmt.Errorf("%w: unknown field %q", ErrInvalidConnectorConfig, k)
		}
		v = strings.TrimSpace(v)
		switch {
		case f.Secret && v != "":
			secrets[k] = v
		case !f.Secret:
			cfg[k] = v
		}
	}
	// A stored secret never follows a changed endpoint: it would be sent to the new host.
	for k := range endpointKeys {
		if old, ok := oldCfg[k]; !ok || old == cfg[k] {
			continue
		}
		for _, f := range d.fields {
			if !f.Secret || strings.TrimSpace(values[f.Key]) != "" {
				continue
			}
			if f.Required && secrets[f.Key] != "" {
				return nil, fmt.Errorf("%w: re-enter %s when changing %s", ErrInvalidConnectorConfig, f.Key, k)
			}
			delete(secrets, f.Key)
		}
	}
	for _, f := range d.fields {
		have := cfg[f.Key]
		if f.Secret {
			have = secrets[f.Key]
		}
		if f.Required && have == "" {
			return nil, fmt.Errorf("%w: %s is required", ErrInvalidConnectorConfig, f.Key)
		}
	}
	if d.validate != nil {
		if err := d.validate(cfg, secrets); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidConnectorConfig, err)
		}
	}
	rec := &domain.Connector{Kind: kind, Status: "configured", UpdatedAt: s.now(), Config: cfg}
	if len(secrets) > 0 {
		if s.box == nil {
			return nil, ErrSecretKeyMissing
		}
		plain, _ := json.Marshal(secrets)
		if rec.SecretsSealed, err = s.box.Seal(plain); err != nil {
			return nil, err
		}
		keys := make([]string, 0, len(secrets))
		for k := range secrets {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		rec.Config = map[string]string{}
		for k, v := range cfg {
			rec.Config[k] = v
		}
		rec.Config[secretKeysMarker] = strings.Join(keys, ",")
	}
	if err := s.repo.Save(ctx, rec); err != nil {
		return nil, err
	}
	v := s.toView(d, rec)
	return &v, nil
}

// Delete disconnects a kind (a missing row is fine).
func (s *ConnectorService) Delete(ctx context.Context, kind string) error {
	d := findDef(kind)
	if d == nil {
		return ErrUnknownConnector
	}
	if !d.updatable {
		return ErrConnectorReadOnly
	}
	return s.repo.Delete(ctx, kind)
}

// Credentials returns the decrypted settings of a kind for internal use (tools, sync).
// The Home Assistant deployment env is the fallback when nothing is stored.
func (s *ConnectorService) Credentials(ctx context.Context, kind string) (config, secrets map[string]string, err error) {
	d := findDef(kind)
	if d == nil {
		return nil, nil, ErrUnknownConnector
	}
	if !d.updatable {
		return nil, nil, ErrConnectorReadOnly
	}
	row, err := s.repo.Get(ctx, kind)
	if err != nil {
		return nil, nil, err
	}
	if row == nil {
		if kind == "homeassistant" && s.envHA() {
			return map[string]string{"url": s.envHAURL}, map[string]string{"token": s.envHAToken}, nil
		}
		return nil, nil, ErrNotConfigured
	}
	if secrets, err = s.loadSecrets(row); err != nil {
		return nil, nil, err
	}
	config, _ = publicConfig(row.Config)
	return config, secrets, nil
}

func scrub(msg string, secrets map[string]string) string {
	for _, v := range secrets {
		if len(v) >= 4 {
			msg = strings.ReplaceAll(msg, v, "***")
		}
	}
	return msg
}

// Test runs the live check and records the result. A failing check is a result (ok=false),
// not an error.
func (s *ConnectorService) Test(ctx context.Context, kind string) (bool, string, error) {
	// The row as checked: the result is stored only if it is still the same afterwards.
	before, err := s.repo.Get(ctx, kind)
	if err != nil {
		return false, "", err
	}
	cfg, secrets, err := s.Credentials(ctx, kind)
	if err != nil {
		return false, "", err
	}
	s.mu.RLock()
	tester := s.testers[kind]
	s.mu.RUnlock()
	if tester == nil {
		return false, "no check is available for this connector", nil
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	checkErr := tester(cctx, cfg, secrets)
	now := s.now()
	ok, msg := checkErr == nil, "connection ok"
	if !ok {
		msg = scrub(checkErr.Error(), secrets)
	}
	if row, _ := s.repo.Get(ctx, kind); row != nil && sameSettings(before, row) {
		row.LastCheckedAt = &now
		if ok {
			row.Status, row.LastError = "ok", ""
		} else {
			row.Status, row.LastError = "error", msg
		}
		if err := s.repo.Save(ctx, row); err != nil {
			return ok, msg, err
		}
	}
	return ok, msg, nil
}

// sameSettings reports whether two stored rows hold the same settings (config and sealed secrets).
func sameSettings(a, b *domain.Connector) bool {
	return a != nil && b != nil && a.UpdatedAt.Equal(b.UpdatedAt) && maps.Equal(a.Config, b.Config) && bytes.Equal(a.SecretsSealed, b.SecretsSealed)
}
