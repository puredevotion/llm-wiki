package config

import (
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Config contains process-level settings.
type Config struct {
	AppEnv     string
	HTTPAddr   string
	AgentToken string
	// HumanToken (KBASE_HUMAN_TOKEN, optional) bootstraps the human
	// principal that decides approvals and manages agents.
	HumanToken   string
	TursoDSN     string
	GraphDBPath  string
	OpenAIAPIKey string

	// Graph (LadybugDB) resource limits. Its defaults (80% of system RAM,
	// unlimited mmap reservation) are unsafe on small hosts.
	GraphBufferPoolBytes uint64
	GraphMaxThreads      uint64
	GraphMaxDBBytes      uint64

	// SecretKey (KBASE_SECRET_KEY, base64, 32 bytes) seals connector secrets at rest.
	SecretKey string

	// Home Assistant (optional): base URL and long-lived access token.
	HAURL   string
	HAToken string

	// HASyncInterval (KBASE_HA_SYNC_INTERVAL_SECONDS, default 300; 0 turns the sync off) is how
	// often kbase and Home Assistant sync. HATodoLists (KBASE_HA_TODO_LISTS) and HACalendars
	// (KBASE_HA_CALENDARS) are the comma-separated entities whose Home Assistant items come into
	// kbase; the defaults apply only when a variable is unset, so set it empty for none.
	HASyncInterval time.Duration
	HATodoLists    []string
	HACalendars    []string

	// ContactsPollInterval (KBASE_CONTACTS_POLL_SECONDS, default 120; 0 turns contact discovery
	// off) is how often incoming WhatsApp and Signal authors are turned into people.
	// OwnerNumber (KBASE_OWNER_NUMBER) is the owner's own number, never made a contact.
	ContactsPollInterval time.Duration
	OwnerNumber          string
	// MessagesMax (KBASE_MESSAGES_MAX, default 25000) is how many WhatsApp and Signal messages
	// are kept, both channels together; the oldest are pruned. The poller above fills the store.
	MessagesMax int

	// ProjectorInterval (KBASE_PROJECTOR_INTERVAL_MS) is how often the
	// activity projector polls the domain-event outbox.
	ProjectorInterval time.Duration
}

// DefaultAgentToken is the well-known development token. It is only accepted
// when APP_ENV is "local".
const DefaultAgentToken = "default-agent-token"

// Validate rejects configurations that are unsafe outside local development.
func (c Config) Validate() error {
	if c.AppEnv == "local" {
		return nil
	}
	if c.AgentToken == "" || c.AgentToken == DefaultAgentToken {
		return errors.New("KBASE_AGENT_TOKEN must be set to a non-default value when APP_ENV is not local")
	}
	return nil
}

// HumanBootstrapToken returns the token for the bootstrap human principal,
// or "" (no human bootstrap) when it is unset, the well-known default token
// or the same as the machine agent token. It fails closed.
func (c Config) HumanBootstrapToken() string {
	if c.HumanToken == "" || c.HumanToken == DefaultAgentToken || c.HumanToken == c.AgentToken {
		return ""
	}
	return c.HumanToken
}

// HAConfigured reports whether both the Home Assistant URL and token are set.
func (c Config) HAConfigured() bool {
	return c.HAURL != "" && c.HAToken != ""
}

func FromEnv() Config {
	// 1. Determine environment
	appEnv := os.Getenv("APP_ENV")
	if appEnv == "" {
		appEnv = "local"
	}

	// 2. Load corresponding .env file
	// We try to load .env.{env} first, then fallback to .env
	envFile := ".env." + appEnv
	if err := godotenv.Load(envFile); err != nil {
		// It's okay if the specific env file is missing, we'll try the default .env
		if err := godotenv.Load(); err != nil {
			log.Printf("No .env file found, relying on environment variables")
		}
	} else {
		log.Printf("Loaded config from %s", envFile)
	}

	return Config{
		AppEnv:       appEnv,
		HTTPAddr:     envOrDefault("KBASE_HTTP_ADDR", ":8080"),
		AgentToken:   envOrDefault("KBASE_AGENT_TOKEN", DefaultAgentToken),
		HumanToken:   os.Getenv("KBASE_HUMAN_TOKEN"),
		TursoDSN:     envOrDefault("KBASE_TURSO_DSN", "file:kbase.db"),
		GraphDBPath:  envOrDefault("KBASE_GRAPH_DB_PATH", "kbase_graph"),
		OpenAIAPIKey: os.Getenv("OPENAI_API_KEY"),

		GraphBufferPoolBytes: envUint("KBASE_GRAPH_BUFFER_MB", 128) << 20,
		GraphMaxThreads:      envUint("KBASE_GRAPH_MAX_THREADS", 2),
		GraphMaxDBBytes:      envUint("KBASE_GRAPH_MAX_DB_MB", 2048) << 20,

		SecretKey: os.Getenv("KBASE_SECRET_KEY"),
		HAURL:     os.Getenv("KBASE_HA_URL"),
		HAToken:   os.Getenv("KBASE_HA_TOKEN"),

		HASyncInterval: time.Duration(envUintZero("KBASE_HA_SYNC_INTERVAL_SECONDS", 300)) * time.Second,
		HATodoLists:    envListUnlessSet("KBASE_HA_TODO_LISTS", "todo.house_tasks"),
		HACalendars:    envListUnlessSet("KBASE_HA_CALENDARS", "calendar.house_duties"),

		ContactsPollInterval: time.Duration(envUintZero("KBASE_CONTACTS_POLL_SECONDS", 120)) * time.Second,
		OwnerNumber:          envOrDefault("KBASE_OWNER_NUMBER", "+31638325884"),
		MessagesMax:          int(envUint("KBASE_MESSAGES_MAX", 25000)),

		ProjectorInterval: time.Duration(envUint("KBASE_PROJECTOR_INTERVAL_MS", 2000)) * time.Millisecond,
	}
}

func envOrDefault(key string, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}

// envList reads a comma-separated list, dropping blanks.
func envList(key, fallback string) []string {
	var out []string
	for _, v := range strings.Split(envOrDefault(key, fallback), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// envListUnlessSet is envList, but the fallback applies only when the variable is unset: set to
// empty it is an empty list.
func envListUnlessSet(key, fallback string) []string {
	if _, ok := os.LookupEnv(key); ok {
		return envList(key, "")
	}
	return envList(key, fallback)
}

// envUintZero is envUint, but an explicit 0 is kept (for example to turn a loop off).
func envUintZero(key string, fallback uint64) uint64 {
	v, err := strconv.ParseUint(strings.TrimSpace(os.Getenv(key)), 10, 64)
	if err != nil {
		return fallback
	}
	return v
}

func envUint(key string, fallback uint64) uint64 {
	v, err := strconv.ParseUint(os.Getenv(key), 10, 64)
	if err != nil || v == 0 {
		return fallback
	}
	return v
}
