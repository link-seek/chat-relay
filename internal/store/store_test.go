package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestBindLookupUnbind(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	if err := s.Bind(ctx, "dm:chat1", "agent-a", "profile-1"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	agent, ok, err := s.AgentFor(ctx, "dm:chat1")
	if err != nil || !ok || agent != "agent-a" {
		t.Fatalf("lookup = %q,%v,%v", agent, ok, err)
	}

	agent, ok, err = s.AgentFor(ctx, "dm:other")
	if err != nil || ok || agent != "" {
		t.Fatalf("unknown key = %q,%v,%v", agent, ok, err)
	}

	key, ok, err := s.ConversationFor(ctx, "agent-a")
	if err != nil || !ok || key != "dm:chat1" {
		t.Fatalf("conversation for agent = %q,%v,%v", key, ok, err)
	}

	bindings, err := s.Bindings(ctx)
	if err != nil || bindings["dm:chat1"] != "agent-a" || len(bindings) != 1 {
		t.Fatalf("bindings = %#v err=%v", bindings, err)
	}

	if err := s.Unbind(ctx, "dm:chat1"); err != nil {
		t.Fatalf("unbind: %v", err)
	}

	if _, ok, err := s.AgentFor(ctx, "dm:chat1"); err != nil || ok {
		t.Fatalf("binding survived unbind: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.ConversationFor(ctx, "agent-a"); err != nil || ok {
		t.Fatalf("reverse binding survived unbind: ok=%v err=%v", ok, err)
	}
}

func TestMarkEventIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	first, err := s.MarkEvent(ctx, "evt-1", "agent-a")
	if err != nil || !first {
		t.Fatalf("first mark = %v,%v", first, err)
	}
	second, err := s.MarkEvent(ctx, "evt-1", "agent-a")
	if err != nil || second {
		t.Fatalf("duplicate accepted: %v,%v", second, err)
	}
}

func TestCursorNeverRewinds(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	if seq, err := s.Cursor(ctx, "agent-a"); err != nil || seq != 0 {
		t.Fatalf("initial cursor = %d,%v", seq, err)
	}
	if err := s.SetCursor(ctx, "agent-a", 10); err != nil {
		t.Fatalf("set 10: %v", err)
	}
	if err := s.SetCursor(ctx, "agent-a", 4); err != nil {
		t.Fatalf("set 4: %v", err)
	}
	seq, err := s.Cursor(ctx, "agent-a")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if seq != 10 {
		t.Fatalf("cursor rewound to %d", seq)
	}
}

func TestOutboxLifecycle(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	now := time.Now()

	id, err := s.Enqueue(ctx, "dm:chat1", `{"text":"hello"}`)
	if err != nil || id == 0 {
		t.Fatalf("enqueue = %d,%v", id, err)
	}

	due, err := s.DueOutbox(ctx, now, 10)
	if err != nil {
		t.Fatalf("due: %v", err)
	}
	if len(due) != 1 || due[0].ID != id || due[0].Conversation != "dm:chat1" {
		t.Fatalf("due items = %#v", due)
	}

	if err := s.MarkSent(ctx, id); err != nil {
		t.Fatalf("mark sent: %v", err)
	}
	due, err = s.DueOutbox(ctx, now, 10)
	if err != nil {
		t.Fatalf("due after sent: %v", err)
	}
	if len(due) != 0 {
		t.Fatalf("sent item still pending: %#v", due)
	}

	id2, err := s.Enqueue(ctx, "dm:chat2", `{"text":"later"}`)
	if err != nil {
		t.Fatalf("enqueue 2: %v", err)
	}
	if err := s.MarkRetry(ctx, id2, 1, now.Add(time.Minute), "rate limited"); err != nil {
		t.Fatalf("mark retry: %v", err)
	}
	due, err = s.DueOutbox(ctx, now, 10)
	if err != nil {
		t.Fatalf("due with backoff: %v", err)
	}
	if len(due) != 0 {
		t.Fatalf("future retry returned early: %#v", due)
	}
	due, err = s.DueOutbox(ctx, now.Add(2*time.Minute), 10)
	if err != nil || len(due) != 1 || due[0].Attempts != 1 {
		t.Fatalf("retry not due after backoff: %#v err=%v", due, err)
	}

	if err := s.MarkFailed(ctx, id2, 5, "permanent"); err != nil {
		t.Fatalf("mark failed: %v", err)
	}
	due, err = s.DueOutbox(ctx, now.Add(time.Hour), 10)
	if err != nil || len(due) != 0 {
		t.Fatalf("failed item became due again: %#v err=%v", due, err)
	}
}

// TestOpenMigratesAnOlderSchema opens a database file that only has the original table
// and proves the migration adds the rest without losing rows.
func TestOpenMigratesAnOlderSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")

	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	if _, err := raw.ExecContext(ctx, `CREATE TABLE conversations (key TEXT PRIMARY KEY, agent_id TEXT NOT NULL, profile_id TEXT NOT NULL, created_at INTEGER NOT NULL)`); err != nil {
		t.Fatalf("create old schema: %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO conversations VALUES ('dm:legacy','agt_old','aprf_old',1)`); err != nil {
		t.Fatalf("seed old row: %v", err)
	}
	if _, err := raw.ExecContext(ctx, `CREATE TABLE pending_launches (conversation TEXT PRIMARY KEY, chat_id TEXT NOT NULL, text TEXT NOT NULL, actor_tenant TEXT NOT NULL, actor_user TEXT NOT NULL, event_id TEXT NOT NULL, expires_at INTEGER NOT NULL)`); err != nil {
		t.Fatalf("create old pending table: %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO pending_launches VALUES ('dm:legacy','oc','hi','t','u','evt',99)`); err != nil {
		t.Fatalf("seed old pending row: %v", err)
	}
	_ = raw.Close()

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	defer store.Close()

	agent, ok, err := store.AgentFor(ctx, "dm:legacy")
	if err != nil || !ok || agent != "agt_old" {
		t.Fatalf("legacy row lost: %q %v %v", agent, ok, err)
	}
	if err := store.Bind(ctx, "dm:new", "agt_new", "aprf"); err != nil {
		t.Fatalf("write after migration: %v", err)
	}
	if _, err := store.MarkEvent(ctx, "evt-1", "agt_new"); err != nil {
		t.Fatalf("dedupe table missing after migration: %v", err)
	}
	if _, err := store.Enqueue(ctx, "dm:new", `{"text":"x"}`); err != nil {
		t.Fatalf("outbox table missing after migration: %v", err)
	}
	pending, ok, err := store.PendingLaunch(ctx, "dm:legacy")
	if err != nil || !ok || pending.MessageID != "" || pending.Attachments != "[]" {
		t.Fatalf("old pending row after migration = %#v,%v,%v", pending, ok, err)
	}
	if err := store.SavePendingLaunch(ctx, PendingLaunch{Conversation: "dm:legacy", ChatID: "oc", Text: "new", MessageID: "om-2", Attachments: "[]", ExpiresAt: 200}); err != nil {
		t.Fatalf("save pending after migration: %v", err)
	}
}

func TestArtifactClaimIsUniqueAndReleasable(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	claimed, err := s.ClaimArtifact(ctx, "oc-1", "art-1")
	if err != nil || !claimed {
		t.Fatalf("first claim = %v,%v", claimed, err)
	}
	claimed, err = s.ClaimArtifact(ctx, "oc-1", "art-1")
	if err != nil || claimed {
		t.Fatalf("second claim = %v,%v", claimed, err)
	}
	if err := s.ReleaseArtifact(ctx, "oc-1", "art-1"); err != nil {
		t.Fatalf("release: %v", err)
	}
	claimed, err = s.ClaimArtifact(ctx, "oc-1", "art-1")
	if err != nil || !claimed {
		t.Fatalf("claim after release = %v,%v", claimed, err)
	}
}

func TestScheduleStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	if at, ok, err := s.ScheduleLastRun(ctx, "daily"); err != nil || ok {
		t.Fatalf("initial = %v, %v, %v; want zero, false, nil", at, ok, err)
	}
	first := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	if err := s.RecordScheduleRun(ctx, "daily", first); err != nil {
		t.Fatalf("record: %v", err)
	}
	at, ok, err := s.ScheduleLastRun(ctx, "daily")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !ok || !at.Equal(first) {
		t.Fatalf("read = %v, %v; want %v, true", at, ok, first)
	}
	if err := s.RecordScheduleRun(ctx, "daily", first.Add(time.Hour)); err != nil {
		t.Fatalf("update: %v", err)
	}
	at, _, _ = s.ScheduleLastRun(ctx, "daily")
	if !at.Equal(first.Add(time.Hour)) {
		t.Fatalf("updated = %v, want %v", at, first.Add(time.Hour))
	}
}
