package bridge

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/link-seek/chat-relay/internal/upstream"
)

// scriptedReader replays frames, then returns io.EOF.
type scriptedReader struct {
	frames []upstream.Frame
	index  int
	closed bool
}

func (r *scriptedReader) Next() (upstream.Frame, error) {
	if r.index >= len(r.frames) {
		return upstream.Frame{}, io.EOF
	}
	frame := r.frames[r.index]
	r.index++
	return frame, nil
}

func (r *scriptedReader) Close() error {
	r.closed = true
	return nil
}

// fakeStreamer fails the first N opens, then serves scripted frames per open call.
type fakeStreamer struct {
	mu        sync.Mutex
	failures  int
	lastSeq   []int64
	script    [][]upstream.Frame
	opens     int
	successes int
}

func (f *fakeStreamer) Opens() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens
}

func (f *fakeStreamer) OpenStream(_ context.Context, _ string, last int64) (upstream.FrameReader, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastSeq = append(f.lastSeq, last)
	f.opens++
	if f.failures > 0 {
		f.failures--
		return nil, errors.New("stream unavailable")
	}
	idx := f.successes
	f.successes++
	frames := []upstream.Frame(nil)
	if idx < len(f.script) {
		frames = f.script[idx]
	} else if len(f.script) > 0 {
		frames = f.script[len(f.script)-1]
	}
	// A real stream never replays events at or before the resume cursor; the fake
	// mirrors that so a reconnect cannot produce duplicate replies.
	filtered := make([]upstream.Frame, 0, len(frames))
	for _, frame := range frames {
		if frame.ID == "" {
			continue
		}
		seq, err := strconv.ParseInt(frame.ID, 10, 64)
		if err != nil || seq <= last {
			continue
		}
		filtered = append(filtered, frame)
	}
	return &scriptedReader{frames: filtered}, nil
}

func waitForCursor(t *testing.T, b *Bridge, agentID string, want int64) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, err := b.store.Cursor(context.Background(), agentID)
		if err != nil {
			t.Fatalf("cursor: %v", err)
		}
		if got >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("cursor never reached %d", want)
}

func waitForOutbox(t *testing.T, b *Bridge, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		due, err := b.store.DueOutbox(context.Background(), b.now(), 10)
		if err != nil {
			t.Fatalf("due outbox: %v", err)
		}
		if len(due) >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("outbox never received %d item(s)", want)
}

func replies(t *testing.T, sender *fakeSender) []string {
	t.Helper()
	_, sent := sender.Sent()
	return sent
}

func newStreamBridge(t *testing.T, streamer Streamer, backoff time.Duration) (*Bridge, *fakeSender) {
	t.Helper()
	b, _, sender, _ := newTestBridge(t)
	b.streamer = streamer
	b.backoff = backoff
	return b, sender
}

func TestRunStreamRepliesAndAdvancesCursor(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	streamer := &fakeStreamer{script: [][]upstream.Frame{{
		{Event: "model_output_delta", Data: `{"event":{"kind":"text_delta","delta":"par"}}`},
		{Event: "model_output", ID: "7", Data: `{"sequence":7,"event_kind":"model_output","content_blocks":[{"type":"text","text":"answer one"}]}`},
		{Event: "model_output", ID: "8", Data: `{"sequence":8,"event_kind":"model_output","content_blocks":[{"type":"text","text":""}]}`},
	}}}
	b, sender := newStreamBridge(t, streamer, 10*time.Millisecond)

	// Seed one binding so Reply can route.
	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-1"

	done := make(chan struct{})
	go func() {
		_ = b.RunStream(ctx, agentID)
		close(done)
	}()

	waitForOutbox(t, b, 1)
	// The second frame (sequence 8, empty text) must be consumed before we stop, or the
	// cursor assertion races the stream worker.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		seq, err := b.store.Cursor(context.Background(), agentID)
		if err != nil {
			t.Fatalf("cursor: %v", err)
		}
		if seq >= 8 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	sent := replies(t, sender)
	if len(sent) != 1 || !strings.Contains(sent[0], "answer one") {
		t.Fatalf("sent = %#v", sent)
	}
	seq, err := b.store.Cursor(context.Background(), agentID)
	if err != nil {
		t.Fatalf("cursor: %v", err)
	}
	if seq != 8 {
		t.Fatalf("cursor = %d, want 8", seq)
	}
}

func TestRunStreamReconnectsAndResumes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Three dropped connections before the first frame, then one successful
	// stream per event. Every reconnect must pass the last consumed sequence so
	// no event is replayed.
	streamer := &fakeStreamer{
		failures: 3,
		script: [][]upstream.Frame{
			{{Event: "model_output", ID: "3", Data: `{"sequence":3,"event_kind":"model_output","content_blocks":[{"type":"text","text":"after reconnect 1"}]}`}},
			{{Event: "model_output", ID: "4", Data: `{"sequence":4,"event_kind":"model_output","content_blocks":[{"type":"text","text":"after reconnect 2"}]}`}},
			{{Event: "model_output", ID: "5", Data: `{"sequence":5,"event_kind":"model_output","content_blocks":[{"type":"text","text":"after reconnect 3"}]}`}},
		},
	}
	b, sender := newStreamBridge(t, streamer, 5*time.Millisecond)
	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-1"

	done := make(chan struct{})
	go func() {
		_ = b.RunStream(ctx, agentID)
		close(done)
	}()

	waitForOutbox(t, b, 3)
	cancel()
	<-done
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}

	if opens := streamer.Opens(); opens < 6 {
		t.Fatalf("opens = %d, want at least 6 (three failures + three successes)", opens)
	}
	sent := replies(t, sender)
	want := []string{"after reconnect 1", "after reconnect 2", "after reconnect 3"}
	if len(sent) != len(want) {
		t.Fatalf("sent = %#v, want %#v", sent, want)
	}
	for i := range want {
		if sent[i] != want[i] {
			t.Fatalf("sent[%d] = %q, want %q (duplicate or out of order)", i, sent[i], want[i])
		}
	}
	if seq, err := b.store.Cursor(context.Background(), agentID); err != nil || seq != 5 {
		t.Fatalf("cursor = %d, %v; want 5", seq, err)
	}
}

func TestRunStreamWithoutStreamerFails(t *testing.T) {
	b, _, _, _ := newTestBridge(t)
	if err := b.RunStream(context.Background(), "agt_x"); err == nil {
		t.Fatal("expected error without a streamer")
	}
}

func TestNextBackoffCaps(t *testing.T) {
	got := nextBackoff(30 * time.Second)
	if got != maxBackoff {
		t.Fatalf("backoff = %v, want %v", got, maxBackoff)
	}
	if nextBackoff(0) != defaultBackoff {
		t.Fatalf("zero backoff not defaulted")
	}
}

func TestEmptyErrorAndDeltaFramesDoNotQueueOutbox(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	streamer := &fakeStreamer{script: [][]upstream.Frame{{
		{Event: "model_output_delta", Data: `{"event":{"kind":"text_delta","delta":"partial"}}`},
		{Event: "error", ID: "1", Data: `{"code":"service_unavailable","error":"upstream hiccup"}`},
		{Event: "model_output", ID: "2", Data: `{"sequence":2,"event_kind":"model_output","content_blocks":[{"type":"even_empty","text":""},{"type":"reasoning","text":"internal"}]}`},
		{Event: "model_output", ID: "3", Data: `{"sequence":3,"event_kind":"model_output","content_blocks":[{"type":"text","text":"only real answer"}]}`},
	}}}
	b, sender := newStreamBridge(t, streamer, 10*time.Millisecond)
	if err := b.HandleMessage(ctx, groupMessage("evt-quiet", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-quiet"

	done := make(chan struct{})
	go func() {
		_ = b.RunStream(ctx, agentID)
		close(done)
	}()
	waitForOutbox(t, b, 1)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		seq, err := b.store.Cursor(context.Background(), agentID)
		if err != nil {
			t.Fatalf("cursor: %v", err)
		}
		if seq >= 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	sent := replies(t, sender)
	if len(sent) != 1 || sent[0] != "only real answer" {
		t.Fatalf("sent = %#v, want only the real text block", sent)
	}
}

func TestToolResultArtifactIsNotAutoSent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	streamer := &fakeStreamer{script: [][]upstream.Frame{{
		{Event: "tool_result", ID: "6", Data: `{"sequence":6,"event_kind":"tool_result","content_blocks":[{"type":"media_ref","artifact_id":"art_tool_result"}]}`},
	}}}
	b, sender := newStreamBridge(t, streamer, 10*time.Millisecond)
	if err := b.HandleMessage(ctx, groupMessage("evt-tool-result", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-tool-result"
	done := make(chan struct{})
	go func() {
		_ = b.RunStream(ctx, agentID)
		close(done)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		seq, err := b.store.Cursor(context.Background(), agentID)
		if err != nil {
			t.Fatalf("cursor: %v", err)
		}
		if seq >= 6 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if files := sender.Files(); len(files) != 0 {
		t.Fatalf("tool_result artifact auto-sent: %#v", files)
	}
}

func TestRestartReplaysFromCursorWithoutRedelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	b1, _, sender1, st := newTestBridge(t)
	streamer1 := &fakeStreamer{script: [][]upstream.Frame{{
		{Event: "model_output", ID: "1", Data: `{"sequence":1,"event_kind":"model_output","content_blocks":[{"type":"text","text":"first"}]}`},
		{Event: "model_output", ID: "2", Data: `{"sequence":2,"event_kind":"model_output","content_blocks":[{"type":"text","text":"second"}]}`},
	}}}
	b1.streamer = streamer1
	b1.backoff = 5 * time.Millisecond
	if err := b1.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-1"

	done1 := make(chan struct{})
	go func() {
		_ = b1.RunStream(ctx, agentID)
		close(done1)
	}()
	waitForOutbox(t, b1, 2)
	waitForCursor(t, b1, agentID, 2)
	cancel()
	<-done1
	if _, err := b1.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush before restart: %v", err)
	}
	if sent := replies(t, sender1); len(sent) != 2 {
		t.Fatalf("before restart sent = %#v, want 2", sent)
	}

	// New process, same SQLite file: the stream must resume at the stored
	// cursor and must not enqueue the already delivered sequence again.
	agents := &fakeAgents{}
	sender2 := &fakeSender{}
	b2, err := New(Options{
		Store:     st,
		Agents:    agents,
		Sender:    sender2,
		ProfileID: "aprf_default",
		TenantID:  "chat-tenant",
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("new bridge: %v", err)
	}
	streamer2 := &fakeStreamer{script: [][]upstream.Frame{{
		{Event: "model_output", ID: "2", Data: `{"sequence":2,"event_kind":"model_output","content_blocks":[{"type":"text","text":"second"}]}`},
		{Event: "model_output", ID: "3", Data: `{"sequence":3,"event_kind":"model_output","content_blocks":[{"type":"text","text":"third"}]}`},
	}}}
	b2.streamer = streamer2
	b2.backoff = 5 * time.Millisecond

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	done2 := make(chan struct{})
	go func() {
		_ = b2.RunStream(ctx2, agentID)
		close(done2)
	}()
	waitForOutbox(t, b2, 1)
	waitForCursor(t, b2, agentID, 3)
	cancel2()
	<-done2
	if _, err := b2.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush after restart: %v", err)
	}

	if got := streamer2.lastSeq; len(got) == 0 || got[0] != 2 {
		t.Fatalf("restart opened at after_sequence=%v, want 2", got)
	}
	sent := replies(t, sender2)
	if len(sent) != 1 || sent[0] != "third" {
		t.Fatalf("after restart sent = %#v, want [third] (no replay)", sent)
	}
	if seq, err := st.Cursor(context.Background(), agentID); err != nil || seq != 3 {
		t.Fatalf("cursor = %d, %v; want 3", seq, err)
	}
}
