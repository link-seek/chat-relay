package config

import (
	"strings"
	"testing"
	"time"
)

func envFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadComplete(t *testing.T) {
	cfg, err := load(envFrom(map[string]string{
		"CHAT_APP_ID":              "app",
		"CHAT_APP_SECRET":          "secret",
		"UPSTREAM_BASE_URL":        "https://example.test/api/v1/",
		"UPSTREAM_ORG_ID":          "org",
		"UPSTREAM_PROJECT_ID":      "project",
		"UPSTREAM_API_TOKEN":       "token",
		"UPSTREAM_PROFILE_ID":      "profile",
		"RELAY_OPERATOR_IDS":       "u1, u2 ,,u3",
		"RELAY_RECONCILE_INTERVAL": "90s",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.DBPath != "/data/relay.db" {
		t.Fatalf("default db path = %q", cfg.DBPath)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Fatalf("default http addr = %q", cfg.HTTPAddr)
	}
	if cfg.UpstreamBaseURL != "https://example.test/api/v1" {
		t.Fatalf("trailing slash not trimmed: %q", cfg.UpstreamBaseURL)
	}
	if cfg.ReconcileInterval != 90*time.Second {
		t.Fatalf("interval = %v", cfg.ReconcileInterval)
	}
	if len(cfg.OperatorIDs) != 3 || cfg.OperatorIDs[0] != "u1" || cfg.OperatorIDs[2] != "u3" {
		t.Fatalf("operator ids = %#v", cfg.OperatorIDs)
	}
}

func TestLoadMissingKeys(t *testing.T) {
	_, err := load(envFrom(map[string]string{
		"CHAT_APP_ID": "app",
	}))
	if err == nil {
		t.Fatal("expected error for missing configuration")
	}
	msg := err.Error()
	for _, key := range []string{"CHAT_APP_SECRET", "UPSTREAM_API_TOKEN", "UPSTREAM_PROFILE_ID"} {
		if !strings.Contains(msg, key) {
			t.Fatalf("error does not name %s: %s", key, msg)
		}
	}
}

func TestLoadBadInterval(t *testing.T) {
	_, err := load(envFrom(map[string]string{
		"CHAT_APP_ID":              "app",
		"CHAT_APP_SECRET":          "secret",
		"UPSTREAM_BASE_URL":        "https://example.test",
		"UPSTREAM_ORG_ID":          "org",
		"UPSTREAM_PROJECT_ID":      "project",
		"UPSTREAM_API_TOKEN":       "token",
		"UPSTREAM_PROFILE_ID":      "profile",
		"RELAY_RECONCILE_INTERVAL": "nonsense",
	}))
	if err == nil || !strings.Contains(err.Error(), "RELAY_RECONCILE_INTERVAL") {
		t.Fatalf("expected interval error, got %v", err)
	}
}

func TestParseSchedules(t *testing.T) {
	schedules, err := parseSchedules(`[{"name":"daily","chat_id":"oc-1","profile_id":"aprf_1","opening":"报告","task":"做日报","every":"24h"}]`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(schedules) != 1 || schedules[0].Name != "daily" || schedules[0].Every != 24*time.Hour || schedules[0].ProfileID != "aprf_1" {
		t.Fatalf("schedules = %#v", schedules)
	}
	if _, err := parseSchedules(`[{"name":"bad","chat_id":"c","profile_id":"p","task":"t","every":"nope"}]`); err == nil {
		t.Fatal("expected invalid duration error")
	}
	if _, err := parseSchedules(`[{"name":"x","chat_id":"c","task":"t","every":"1h"}]`); err == nil {
		t.Fatal("expected missing profile error")
	}
}
