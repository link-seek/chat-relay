package store

import (
	"context"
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
