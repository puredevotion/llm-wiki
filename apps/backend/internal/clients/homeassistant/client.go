// Package homeassistant is a small REST client for Home Assistant
// (https://developers.home-assistant.io/docs/api/rest/). It authenticates with a
// long-lived access token and never includes that token in an error.
package homeassistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	// ErrUnauthorized means Home Assistant rejected the token (401 or 403).
	ErrUnauthorized = errors.New("home assistant: unauthorized")
	// ErrNotFound means the entity or endpoint does not exist (404).
	ErrNotFound = errors.New("home assistant: not found")
)

// Home Assistant entity ids, domains and services are lowercase snake_case.
// Checking them keeps caller input out of the request path.
var (
	entityRe = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)
	identRe  = regexp.MustCompile(`^[a-z0-9_]+$`)
)

const maxBody = 32 << 20

// Client talks to one Home Assistant instance.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// New returns a client for baseURL (for example http://192.168.178.221:8123).
func New(baseURL, token string) (*Client, error) {
	if token == "" {
		return nil, errors.New("home assistant: token is required")
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("home assistant: url must be an http(s) URL with a host")
	}
	return &Client{
		base:  strings.TrimRight(u.String(), "/"),
		token: token,
		http:  &http.Client{Timeout: 15 * time.Second, CheckRedirect: noRedirects},
	}, nil
}

// noRedirects keeps every request on the configured Home Assistant: a 3xx is returned as is and
// treated as an error, so the token is never re-sent elsewhere (or in clear after an https to http
// hop) and a 307/308 never replays a service call.
func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Config is the subset of /api/config the knowledge base uses.
type Config struct {
	LocationName string `json:"location_name"`
	Version      string `json:"version"`
	State        string `json:"state"`
	TimeZone     string `json:"time_zone"`
}

// State is one entity state.
type State struct {
	EntityID    string         `json:"entity_id"`
	State       string         `json:"state"`
	Attributes  map[string]any `json:"attributes,omitempty"`
	LastChanged string         `json:"last_changed,omitempty"`
	LastUpdated string         `json:"last_updated,omitempty"`
}

// Domain is the part of the entity id before the dot, for example "light".
func (s State) Domain() string {
	d, _, _ := strings.Cut(s.EntityID, ".")
	return d
}

// ServiceDomain lists the services of one domain.
type ServiceDomain struct {
	Domain   string
	Services []string // sorted
}

// Ping checks that the API is reachable and the token is accepted.
func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/api/", nil, nil)
}

// Config returns the instance configuration.
func (c *Client) Config(ctx context.Context) (*Config, error) {
	var cfg Config
	if err := c.do(ctx, http.MethodGet, "/api/config", nil, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// States returns every entity state.
func (c *Client) States(ctx context.Context) ([]State, error) {
	var out []State
	if err := c.do(ctx, http.MethodGet, "/api/states", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// StatesByDomain returns the states of one domain, for example "light".
func (c *Client) StatesByDomain(ctx context.Context, domain string) ([]State, error) {
	if !identRe.MatchString(domain) {
		return nil, fmt.Errorf("home assistant: invalid domain %q", domain)
	}
	all, err := c.States(ctx)
	if err != nil {
		return nil, err
	}
	var out []State
	for _, s := range all {
		if s.Domain() == domain {
			out = append(out, s)
		}
	}
	return out, nil
}

// State returns one entity.
func (c *Client) State(ctx context.Context, entityID string) (*State, error) {
	if !entityRe.MatchString(entityID) {
		return nil, fmt.Errorf("home assistant: invalid entity id %q", entityID)
	}
	var s State
	if err := c.do(ctx, http.MethodGet, "/api/states/"+entityID, nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Services lists the available services per domain.
func (c *Client) Services(ctx context.Context) ([]ServiceDomain, error) {
	var raw []struct {
		Domain   string                     `json:"domain"`
		Services map[string]json.RawMessage `json:"services"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/services", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]ServiceDomain, 0, len(raw))
	for _, d := range raw {
		names := make([]string, 0, len(d.Services))
		for n := range d.Services {
			names = append(names, n)
		}
		sort.Strings(names)
		out = append(out, ServiceDomain{Domain: d.Domain, Services: names})
	}
	return out, nil
}

// CallService runs a service, for example ("light", "turn_on", {"entity_id": "light.kitchen"}),
// and returns the states that changed. This acts on the real home: callers decide who may use it.
func (c *Client) CallService(ctx context.Context, domain, service string, data map[string]any) ([]State, error) {
	if !identRe.MatchString(domain) || !identRe.MatchString(service) {
		return nil, fmt.Errorf("home assistant: invalid domain or service %q.%q", domain, service)
	}
	if data == nil {
		data = map[string]any{}
	}
	body, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("home assistant: encode service data: %w", err)
	}
	var changed []State
	if err := c.do(ctx, http.MethodPost, "/api/services/"+domain+"/"+service, body, &changed); err != nil {
		return nil, err
	}
	return changed, nil
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return fmt.Errorf("home assistant: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// net/http wraps the URL, never the headers, so the token cannot leak here.
		return fmt.Errorf("home assistant: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("home assistant: read response: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		// The response body is left out on purpose: it may echo request data.
		return fmt.Errorf("home assistant: %s %s: status %d", method, path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("home assistant: decode response: %w", err)
	}
	return nil
}
