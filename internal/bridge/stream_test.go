package bridge

import (
	"context"
	"errors"
	"io"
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
	mu       sync.Mutex
	failures int
	lastSeq  []int64
	script   [][]upstream.Frame
	opens    int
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
	idx := f.opens - 1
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

	streamer := &fakeStreamer{
		failures: 1,
		script: [][]upstream.Frame{{
			{Event: "model_output", ID: "3", Data: `{"sequence":3,"event_kind":"model_output","content_blocks":[{"type":"text","text":"after reconnect"}]}`},
		}},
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

	waitForOutbox(t, b, 1)
	cancel()
	<-done
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}

	if opens := streamer.Opens(); opens < 2 {
		t.Fatalf("opens = %d, want at least 2 (one failure + one success)", opens)
	}
	sent := replies(t, sender)
	if len(sent) != 1 || sent[0] != "after reconnect" {
		t.Fatalf("sent = %#v", sent)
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
