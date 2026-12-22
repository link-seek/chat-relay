package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Config holds every runtime setting. Values come from the environment only:
// nothing secret is read from files, flags or the database.
type Config struct {
	ChatAppID         string
	ChatAppSecret     string
	UpstreamBaseURL   string
	UpstreamOrgID     string
	UpstreamProjectID string
	UpstreamAPIToken  string
	UpstreamProfileID string
	// UpstreamProfiles is an optional list of named profiles ("name=id,name=id").
	// When it has more than one entry, an unknown conversation gets a selection card
	// instead of launching with the default profile.
	UpstreamProfiles []ProfileOption
	// Schedules are optional scheduled threads ("RELAY_SCHEDULES" JSON).
	Schedules []Schedule

	DBPath            string
	OperatorIDs       []string
	HTTPAddr          string
	ReconcileInterval time.Duration
	LogLevel          string
}

// Schedule is one recurring thread/agent job.
type Schedule struct {
	Name      string
	ChatID    string
	ProfileID string
	Opening   string
	Task      string
	Every     time.Duration
}

// ProfileOption is a named launch profile.
type ProfileOption struct {
	Name string
	ID   string
}

// Load reads the process environment.
func Load() (*Config, error) {
	return load(os.Getenv)
}

// load is the testable core: it takes a lookup function instead of the real environment.
func load(get func(string) string) (*Config, error) {
	cfg := &Config{
		ChatAppID:         strings.TrimSpace(get("CHAT_APP_ID")),
		ChatAppSecret:     strings.TrimSpace(get("CHAT_APP_SECRET")),
		UpstreamBaseURL:   strings.TrimRight(strings.TrimSpace(get("UPSTREAM_BASE_URL")), "/"),
		UpstreamOrgID:     strings.TrimSpace(get("UPSTREAM_ORG_ID")),
		UpstreamProjectID: strings.TrimSpace(get("UPSTREAM_PROJECT_ID")),
		UpstreamAPIToken:  strings.TrimSpace(get("UPSTREAM_API_TOKEN")),
		UpstreamProfileID: strings.TrimSpace(get("UPSTREAM_PROFILE_ID")),
		DBPath:            strings.TrimSpace(get("RELAY_DB_PATH")),
		HTTPAddr:          strings.TrimSpace(get("RELAY_HTTP_ADDR")),
		LogLevel:          strings.TrimSpace(get("RELAY_LOG_LEVEL")),
	}

	required := []struct{ name, value string }{
		{"CHAT_APP_ID", cfg.ChatAppID},
		{"CHAT_APP_SECRET", cfg.ChatAppSecret},
		{"UPSTREAM_BASE_URL", cfg.UpstreamBaseURL},
		{"UPSTREAM_ORG_ID", cfg.UpstreamOrgID},
		{"UPSTREAM_PROJECT_ID", cfg.UpstreamProjectID},
		{"UPSTREAM_API_TOKEN", cfg.UpstreamAPIToken},
		{"UPSTREAM_PROFILE_ID", cfg.UpstreamProfileID},
	}
	var missing []string
	for _, item := range required {
		if item.value == "" {
			missing = append(missing, item.name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}

	if cfg.DBPath == "" {
		cfg.DBPath = "/data/relay.db"
	}
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = ":8080"
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = "info"
	}

	interval := get("RELAY_RECONCILE_INTERVAL")
	if interval == "" {
		cfg.ReconcileInterval = 5 * time.Minute
	} else {
		parsed, err := time.ParseDuration(interval)
		if err != nil {
			return nil, fmt.Errorf("RELAY_RECONCILE_INTERVAL: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("RELAY_RECONCILE_INTERVAL must be positive, got %q", interval)
		}
		cfg.ReconcileInterval = parsed
	}

	cfg.OperatorIDs = splitIDs(get("RELAY_OPERATOR_IDS"))

	profiles, err := parseProfiles(get("UPSTREAM_PROFILES"))
	if err != nil {
		return nil, err
	}
	cfg.UpstreamProfiles = profiles

	schedules, err := parseSchedules(get("RELAY_SCHEDULES"))
	if err != nil {
		return nil, err
	}
	cfg.Schedules = schedules

	return cfg, nil
}

// parseSchedules parses the optional RELAY_SCHEDULES JSON array.
func parseSchedules(raw string) ([]Schedule, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var items []struct {
		Name      string `json:"name"`
		ChatID    string `json:"chat_id"`
		ProfileID string `json:"profile_id"`
		Opening   string `json:"opening"`
		Task      string `json:"task"`
		Every     string `json:"every"`
	}
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, fmt.Errorf("RELAY_SCHEDULES: %w", err)
	}
	var out []Schedule
	seen := map[string]bool{}
	for i, item := range items {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = fmt.Sprintf("schedule-%d", i+1)
		}
		if seen[name] {
			return nil, fmt.Errorf("RELAY_SCHEDULES: duplicate name %q", name)
		}
		seen[name] = true
		if strings.TrimSpace(item.ChatID) == "" || strings.TrimSpace(item.ProfileID) == "" || strings.TrimSpace(item.Task) == "" {
			return nil, fmt.Errorf("RELAY_SCHEDULES: %s needs chat_id, profile_id and task", name)
		}
		every, err := time.ParseDuration(strings.TrimSpace(item.Every))
		if err != nil || every <= 0 {
			return nil, fmt.Errorf("RELAY_SCHEDULES: %s has invalid every %q", name, item.Every)
		}
		out = append(out, Schedule{
			Name: name, ChatID: strings.TrimSpace(item.ChatID), ProfileID: strings.TrimSpace(item.ProfileID),
			Opening: item.Opening, Task: item.Task, Every: every,
		})
	}
	return out, nil
}

// parseProfiles parses "name=id,name=id". Empty input yields nil.
func parseProfiles(raw string) ([]ProfileOption, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []ProfileOption
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, id, ok := strings.Cut(part, "=")
		name = strings.TrimSpace(name)
		id = strings.TrimSpace(id)
		if !ok || name == "" || id == "" {
			return nil, fmt.Errorf("UPSTREAM_PROFILES: invalid entry %q (want name=id)", part)
		}
		if seen[name] {
			return nil, fmt.Errorf("UPSTREAM_PROFILES: duplicate profile name %q", name)
		}
		seen[name] = true
		out = append(out, ProfileOption{Name: name, ID: id})
	}
	return out, nil
}

// splitIDs turns a comma separated allowlist into a trimmed, non-empty slice.
func splitIDs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	ids := make([]string, 0, len(parts))
	for _, part := range parts {
		if id := strings.TrimSpace(part); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
