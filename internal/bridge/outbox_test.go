package bridge

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/store"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// flakySender fails the first N sends, then delegates to the recording fake.
type flakySender struct {
	inner    *fakeSender
	mu       sync.Mutex
	failures int
	calls    int
}

func (f *flakySender) SendText(ctx context.Context, chatID, text, uuid string) (string, error) {
	f.mu.Lock()
	f.calls++
	fail := f.failures > 0
	if fail {
		f.failures--
	}
	f.mu.Unlock()
	if fail {
		return "", errors.New("chat unavailable")
	}
	return f.inner.SendText(ctx, chatID, text, uuid)
}

func (f *flakySender) SendCard(ctx context.Context, chatID, cardJSON, uuid string) (string, error) {
	return f.inner.SendCard(ctx, chatID, cardJSON, uuid)
}

func (f *flakySender) Sent() ([]string, []string) { return f.inner.Sent() }

func TestReplyQueuesAndFlushDelivers(t *testing.T) {
	ctx := context.Background()
	b, _, sender, _ := newTestBridge(t)
	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:thread:om-1:evt-1"

	if err := b.Reply(ctx, agentID, "queued answer", "uuid-q"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if _, texts := sender.Sent(); len(texts) != 0 {
		t.Fatalf("send happened before flush: %#v", texts)
	}

	sent, err := b.FlushOutbox(ctx)
	if err != nil {
		t.Fatalf("flush: %v", err)
	}
	if sent != 1 {
		t.Fatalf("sent = %d, want 1", sent)
	}
	if _, texts := sender.Sent(); len(texts) != 1 || texts[0] != "queued answer" {
		t.Fatalf("texts = %#v", texts)
	}
}

func TestFlushOutboxRetriesThenGivesUp(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sender := &flakySender{inner: &fakeSender{}, failures: maxOutboxAttempts}
	b, err := New(Options{
		Store: st, Agents: &fakeAgents{}, Sender: sender,
		ProfileID: "aprf", TenantID: "t", Logger: testLogger(),
	})
	if err != nil {
		t.Fatalf("bridge: %v", err)
	}

	clock := time.Now()
	b.now = func() time.Time { return clock }

	if err := st.Bind(ctx, "dm:oc-1", "agt_1", "aprf"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := b.Reply(ctx, "agt_1", "never delivered", "uuid-x"); err != nil {
		t.Fatalf("reply: %v", err)
	}

	for attempt := 1; attempt <= maxOutboxAttempts; attempt++ {
		if _, err := b.FlushOutbox(ctx); err != nil {
			t.Fatalf("flush %d: %v", attempt, err)
		}
		clock = clock.Add(outboxMaxBackoff + time.Second) // let the next retry come due
	}

	if sender.calls < maxOutboxAttempts {
		t.Fatalf("sender calls = %d, want >= %d", sender.calls, maxOutboxAttempts)
	}
	// The row must be retired, not retried forever.
	due, err := st.DueOutbox(ctx, clock.Add(24*time.Hour), 10)
	if err != nil || len(due) != 0 {
		t.Fatalf("failed row still due: %#v err=%v", due, err)
	}
}

func TestOutboxBackoffCaps(t *testing.T) {
	if got := outboxBackoff(1); got != outboxBaseBackoff {
		t.Fatalf("attempt 1 = %v", got)
	}
	if got := outboxBackoff(20); got != outboxMaxBackoff {
		t.Fatalf("attempt 20 = %v", got)
	}
	if outboxBackoff(0) != outboxBaseBackoff {
		t.Fatalf("attempt 0 not base")
	}
}

func TestChatIDFromKey(t *testing.T) {
	if id, ok := chat.ChatIDFromKey("dm:oc-1"); !ok || id != "oc-1" {
		t.Fatalf("dm = %q,%v", id, ok)
	}
	if id, ok := chat.ChatIDFromKey("chat:oc-1:thread:om-1"); !ok || id != "oc-1" {
		t.Fatalf("thread = %q,%v", id, ok)
	}
}
