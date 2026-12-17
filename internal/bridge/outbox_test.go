package bridge

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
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
	err      error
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
		if f.err != nil {
			return "", f.err
		}
		return "", errors.New("chat unavailable")
	}
	return f.inner.SendText(ctx, chatID, text, uuid)
}

func (f *flakySender) SendCard(ctx context.Context, chatID, cardJSON, uuid string) (string, error) {
	return f.inner.SendCard(ctx, chatID, cardJSON, uuid)
}

func (f *flakySender) SendFile(ctx context.Context, chatID, filename, contentType string, data []byte, uuid string) (string, error) {
	return f.inner.SendFile(ctx, chatID, filename, contentType, data, uuid)
}

func (f *flakySender) UpdateCard(ctx context.Context, messageID, cardJSON string) error {
	return f.inner.UpdateCard(ctx, messageID, cardJSON)
}

func (f *flakySender) Sent() ([]string, []string) { return f.inner.Sent() }

func TestReplyQueuesAndFlushDelivers(t *testing.T) {
	ctx := context.Background()
	b, _, sender, _ := newTestBridge(t)
	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-1"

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

func TestFlushOutboxHonorsRetryAfter(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sender := &flakySender{
		inner:    &fakeSender{},
		failures: 1,
		err:      &chat.Error{Status: 429, Code: 99991400, Msg: "rate limited", RetryAfter: 90 * time.Second},
	}
	b, err := New(Options{Store: st, Agents: &fakeAgents{}, Sender: sender, ProfileID: "p", TenantID: "t", Logger: testLogger()})
	if err != nil {
		t.Fatalf("bridge: %v", err)
	}
	clock := time.Now()
	b.now = func() time.Time { return clock }

	if err := st.Bind(ctx, "dm:oc-1", "agt_1", "p"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := b.Reply(ctx, "agt_1", "text", "uuid"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if _, err := b.FlushOutbox(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}

	if due, _ := st.DueOutbox(ctx, clock.Add(30*time.Second), 10); len(due) != 0 {
		t.Fatalf("retried before Retry-After: %#v", due)
	}
	if due, _ := st.DueOutbox(ctx, clock.Add(91*time.Second), 10); len(due) != 1 {
		t.Fatalf("retry not due after Retry-After: %#v", due)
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

func TestReplySplitsLongTextIntoBoundedChunks(t *testing.T) {
	ctx := context.Background()
	b, _, sender, _ := newTestBridge(t)
	if err := b.HandleMessage(ctx, groupMessage("evt-long", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-long"
	long := strings.Repeat("0123456789abcdef\n", 5000)
	if len(long) <= chat.MaxTextBytes {
		t.Fatalf("fixture too short: %d", len(long))
	}
	if err := b.Reply(ctx, agentID, long, "out:long"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	for i := 0; i < 5; i++ {
		if _, err := b.FlushOutbox(ctx); err != nil {
			t.Fatalf("flush: %v", err)
		}
	}
	_, texts := sender.Sent()
	if len(texts) < 2 {
		t.Fatalf("chunks sent = %d, want multiple", len(texts))
	}
	for i, chunk := range texts {
		if len(chunk) > chat.MaxTextBytes {
			t.Fatalf("chunk %d = %d bytes (>%d)", i, len(chunk), chat.MaxTextBytes)
		}
	}
	if got := strings.Join(texts, ""); got != long {
		t.Fatalf("reassembled long output differs (got %d bytes, want %d)", len(got), len(long))
	}
}

func TestBotRemovedChatErrorDoesNotStopLaterSends(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sender := &flakySender{
		inner:    &fakeSender{},
		failures: 1,
		err:      &chat.Error{Status: 400, Code: 230002, Msg: "bot is not in the chat"},
	}
	b, err := New(Options{Store: st, Agents: &fakeAgents{}, Sender: sender, ProfileID: "p", TenantID: "t", Logger: testLogger()})
	if err != nil {
		t.Fatalf("bridge: %v", err)
	}
	clock := time.Now()
	b.now = func() time.Time { return clock }
	if err := st.Bind(ctx, "dm:oc-1", "agt_1", "p"); err != nil {
		t.Fatalf("bind: %v", err)
	}

	if err := b.Reply(ctx, "agt_1", "first", "uuid-1"); err != nil {
		t.Fatalf("reply 1: %v", err)
	}
	if _, err := b.FlushOutbox(ctx); err != nil {
		t.Fatalf("flush failure path: %v", err)
	}
	if _, texts := sender.Sent(); len(texts) != 0 {
		t.Fatalf("failed send delivered: %#v", texts)
	}

	clock = clock.Add(outboxBaseBackoff + time.Second)
	if err := b.Reply(ctx, "agt_1", "later", "uuid-2"); err != nil {
		t.Fatalf("reply 2: %v", err)
	}
	if _, err := b.FlushOutbox(ctx); err != nil {
		t.Fatalf("flush after recovery: %v", err)
	}
	_, texts := sender.Sent()
	if len(texts) != 2 || texts[0] != "first" || texts[1] != "later" {
		t.Fatalf("texts after bot-removed error = %#v", texts)
	}
}
