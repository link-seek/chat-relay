package bridge

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"

	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/store"
	"github.com/link-seek/chat-relay/internal/upstream"
)

type fakeAgents struct {
	mu              sync.Mutex
	launches        []upstream.LaunchRequest
	inputs          []string
	inputKeys       []string
	launchCalls     int
	inputCalls      int
	launchErr       error
	inputErr        error
	inputsFiles     [][]upstream.InputFile
	interactions    []upstream.Interaction
	allInteractions []upstream.Interaction
	allErr          error
	openErr         error
	resolves        []string
	resolvedAnswers []upstream.Answer
	resolveActors   []upstream.Actor
	resolveErr      error
	artifacts       map[string]upstream.ArtifactFile
	artifactErr     error
	artifactCalls   []string
	readyCalls      []upstream.ToolCall
	toolCallsErr    error
	toolResultCalls []upstream.ToolResult
	toolResultIDs   []string
	toolSubmitErr   error
}

func (f *fakeAgents) Launch(_ context.Context, req upstream.LaunchRequest) (upstream.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.launchCalls++
	f.launches = append(f.launches, req)
	if f.launchErr != nil {
		return upstream.Agent{}, f.launchErr
	}
	return upstream.Agent{ID: "agt_" + req.IdempotencyKey}, nil
}

func (f *fakeAgents) OpenInteractions(_ context.Context, _ string) ([]upstream.Interaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.interactions, f.openErr
}

func (f *fakeAgents) AllInteractions(_ context.Context, _ string) ([]upstream.Interaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.allErr != nil {
		return nil, f.allErr
	}
	if f.allInteractions != nil {
		return f.allInteractions, nil
	}
	return f.interactions, nil
}

func (f *fakeAgents) Resolve(_ context.Context, _, interactionID string, answers []upstream.Answer, actor upstream.Actor) (upstream.Interaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolves = append(f.resolves, interactionID)
	f.resolvedAnswers = append(f.resolvedAnswers, answers...)
	f.resolveActors = append(f.resolveActors, actor)
	if f.resolveErr != nil {
		return upstream.Interaction{}, f.resolveErr
	}
	return upstream.Interaction{ID: interactionID, State: "resolved"}, nil
}

func (f *fakeAgents) SendInput(_ context.Context, _ string, text string, _ upstream.Actor, key string, files ...upstream.InputFile) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputCalls++
	f.inputs = append(f.inputs, text)
	f.inputKeys = append(f.inputKeys, key)
	f.inputsFiles = append(f.inputsFiles, append([]upstream.InputFile(nil), files...))
	return f.inputErr
}

func (f *fakeAgents) ReadyToolCalls(_ context.Context) ([]upstream.ToolCall, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readyCalls, f.toolCallsErr
}

func (f *fakeAgents) SubmitToolCallResult(_ context.Context, agentID, toolCallID string, result upstream.ToolResult) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toolResultCalls = append(f.toolResultCalls, result)
	f.toolResultIDs = append(f.toolResultIDs, agentID+":"+toolCallID)
	return f.toolSubmitErr
}

func (f *fakeAgents) DownloadArtifact(_ context.Context, _, artifactID string) (upstream.ArtifactFile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.artifactCalls = append(f.artifactCalls, artifactID)
	if f.artifactErr != nil {
		return upstream.ArtifactFile{}, f.artifactErr
	}
	artifact, ok := f.artifacts[artifactID]
	if !ok {
		return upstream.ArtifactFile{}, errors.New("artifact not found")
	}
	return artifact, nil
}

type fakeSender struct {
	mu          sync.Mutex
	sent        []string
	chats       []string
	cards       []string
	cardChats   []string
	files       []sentFile
	updates     []cardUpdate
	threadTexts []sentThread
	threadFiles []sentThreadFile
	threadCards []sentThreadCard
}

type sentThread struct {
	ChatID  string
	ReplyTo string
	Text    string
	UUID    string
}

type sentThreadFile struct {
	ChatID   string
	ReplyTo  string
	Filename string
}

type sentThreadCard struct {
	ChatID  string
	ReplyTo string
}

type cardUpdate struct {
	MessageID string
	CardJSON  string
}

type sentFile struct {
	ChatID      string
	Filename    string
	ContentType string
	Data        []byte
	UUID        string
}

func (f *fakeSender) Sent() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.chats...), append([]string(nil), f.sent...)
}

func (f *fakeSender) Cards() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cardChats...), append([]string(nil), f.cards...)
}

func (f *fakeSender) SendCard(_ context.Context, chatID, cardJSON, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cards = append(f.cards, cardJSON)
	f.cardChats = append(f.cardChats, chatID)
	return "om-card-1", nil
}

func (f *fakeSender) UpdateCard(_ context.Context, messageID, cardJSON string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, cardUpdate{MessageID: messageID, CardJSON: cardJSON})
	return nil
}

func (f *fakeSender) Updates() []cardUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cardUpdate(nil), f.updates...)
}

func (f *fakeSender) SendText(_ context.Context, chatID, text, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, text)
	f.chats = append(f.chats, chatID)
	return "om-out", nil
}

func (f *fakeSender) SendTextThread(_ context.Context, chatID, replyTo, text, uuid string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.threadTexts = append(f.threadTexts, sentThread{ChatID: chatID, ReplyTo: replyTo, Text: text, UUID: uuid})
	return "om-thread-text", nil
}

func (f *fakeSender) SendCardThread(_ context.Context, chatID, replyTo, _ string, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.threadCards = append(f.threadCards, sentThreadCard{ChatID: chatID, ReplyTo: replyTo})
	return "om-thread-card", nil
}

func (f *fakeSender) SendFileThread(_ context.Context, chatID, replyTo, filename, _ string, _ []byte, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.threadFiles = append(f.threadFiles, sentThreadFile{ChatID: chatID, ReplyTo: replyTo, Filename: filename})
	return "om-thread-file", nil
}

func (f *fakeSender) SendFile(_ context.Context, chatID, filename, contentType string, data []byte, uuid string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files = append(f.files, sentFile{
		ChatID:      chatID,
		Filename:    filename,
		ContentType: contentType,
		Data:        append([]byte(nil), data...),
		UUID:        uuid,
	})
	return "om-file-out", nil
}

func (f *fakeSender) Files() []sentFile {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentFile(nil), f.files...)
}

func newTestBridge(t *testing.T) (*Bridge, *fakeAgents, *fakeSender, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	agents := &fakeAgents{}
	sender := &fakeSender{}
	b, err := New(Options{
		Store:     st,
		Agents:    agents,
		Sender:    sender,
		ProfileID: "aprf_default",
		TenantID:  "chat-tenant",
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("new bridge: %v", err)
	}
	return b, agents, sender, st
}

func groupMessage(eventID, messageID string) chat.Message {
	return chat.Message{
		EventID:    eventID,
		ChatID:     "oc-1",
		ChatType:   "group",
		MessageID:  messageID,
		SenderID:   "ou_user",
		SenderType: "user",
		Text:       "hello",
		Mentions:   []chat.Mention{{Key: "@_user_1", Name: "relay", UserID: "ou_bot"}},
	}
}

func TestFirstMentionLaunchesAndSecondInputs(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newTestBridge(t)

	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("first message: %v", err)
	}
	if agents.launchCalls != 1 || agents.inputCalls != 0 {
		t.Fatalf("calls after first = launch %d input %d", agents.launchCalls, agents.inputCalls)
	}
	launch := agents.launches[0]
	if launch.IdempotencyKey != "launch:chat:oc-1:evt-1" {
		t.Fatalf("launch key = %q", launch.IdempotencyKey)
	}
	if launch.Actor.UserID != "ou_user" || launch.Actor.TenantID != "chat-tenant" {
		t.Fatalf("actor = %#v", launch.Actor)
	}
	if launch.ProfileID != "aprf_default" {
		t.Fatalf("profile = %q", launch.ProfileID)
	}

	// A plain group has no thread: the second message must land on the same key.
	reply := groupMessage("evt-2", "om-2")
	if err := b.HandleMessage(ctx, reply); err != nil {
		t.Fatalf("second message: %v", err)
	}
	if agents.launchCalls != 1 || agents.inputCalls != 1 {
		t.Fatalf("calls after second = launch %d input %d", agents.launchCalls, agents.inputCalls)
	}
	if agents.inputKeys[0] != "input:evt-2" {
		t.Fatalf("input key = %q", agents.inputKeys[0])
	}
}

func TestDifferentThreadsGetDifferentAgents(t *testing.T) {
	ctx := context.Background()
	b, agents, _, st := newTestBridge(t)

	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("first: %v", err)
	}
	second := groupMessage("evt-2", "om-9")
	second.ThreadID = "om-9" // a real thread root makes it a different conversation
	if err := b.HandleMessage(ctx, second); err != nil {
		t.Fatalf("second: %v", err)
	}
	if agents.launchCalls != 2 {
		t.Fatalf("launches = %d, want 2", agents.launchCalls)
	}
	keys := map[string]bool{}
	for _, bnd := range []string{"chat:oc-1", "chat:oc-1:thread:om-9"} {
		agent, ok, err := st.AgentFor(ctx, bnd)
		if err != nil || !ok {
			t.Fatalf("binding %s missing: %v", bnd, err)
		}
		keys[agent] = true
	}
	if len(keys) != 2 {
		t.Fatalf("agents not distinct: %#v", keys)
	}
}

func TestDuplicateEventIsNoOp(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newTestBridge(t)

	msg := groupMessage("evt-1", "om-1")
	if err := b.HandleMessage(ctx, msg); err != nil {
		t.Fatalf("first: %v", err)
	}
	if err := b.HandleMessage(ctx, msg); err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	if agents.launchCalls != 1 || agents.inputCalls != 0 {
		t.Fatalf("duplicate caused calls: launch %d input %d", agents.launchCalls, agents.inputCalls)
	}
}

func TestIgnoresBotAndUnmentionedGroupMessages(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newTestBridge(t)

	bot := groupMessage("evt-bot", "om-bot")
	bot.SenderType = "app"
	if err := b.HandleMessage(ctx, bot); err != nil {
		t.Fatalf("bot message: %v", err)
	}

	unmentioned := groupMessage("evt-un", "om-un")
	unmentioned.Mentions = nil
	if err := b.HandleMessage(ctx, unmentioned); err != nil {
		t.Fatalf("unmentioned: %v", err)
	}

	if agents.launchCalls != 0 || agents.inputCalls != 0 {
		t.Fatalf("ignored messages caused calls: launch %d input %d", agents.launchCalls, agents.inputCalls)
	}
}

func TestDirectMessageStartsWithoutMention(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newTestBridge(t)

	dm := chat.Message{
		EventID: "evt-dm", ChatID: "oc-dm", ChatType: "p2p",
		MessageID: "om-dm", SenderID: "ou_user", SenderType: "user", Text: "hi",
	}
	if err := b.HandleMessage(ctx, dm); err != nil {
		t.Fatalf("dm: %v", err)
	}
	if agents.launchCalls != 1 {
		t.Fatalf("launches = %d", agents.launchCalls)
	}
	if agents.launches[0].IdempotencyKey != "launch:dm:oc-dm:evt-dm" {
		t.Fatalf("key = %q", agents.launches[0].IdempotencyKey)
	}
}

func TestInputConflictIsTreatedAsDelivered(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newTestBridge(t)
	agents.inputErr = &upstream.APIError{Status: 409, Code: "idempotency_key_conflict"}

	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("first: %v", err)
	}
	if err := b.HandleMessage(ctx, groupMessage("evt-2", "om-1")); err != nil {
		t.Fatalf("conflict should be absorbed, got %v", err)
	}

	agents.inputErr = errors.New("boom")
	if err := b.HandleMessage(ctx, groupMessage("evt-3", "om-1")); err == nil {
		t.Fatal("expected hard error to surface")
	}
}

func TestReplyRoutesToBoundChat(t *testing.T) {
	ctx := context.Background()
	b, _, sender, _ := newTestBridge(t)

	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Agent id is derived from the launch key in the fake.
	if err := b.Reply(ctx, "agt_launch:chat:oc-1:evt-1", "done", "uuid-1"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if _, err := b.FlushOutbox(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	chats, sent := sender.Sent()
	if len(sent) != 1 || sent[0] != "done" || chats[0] != "oc-1" {
		t.Fatalf("sent = %#v chats = %#v", sent, chats)
	}
}

func TestReplyArtifactDoesNotDuplicate(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, _ := newTestBridge(t)
	agents.artifacts = map[string]upstream.ArtifactFile{
		"art_dup": {Filename: "dup.txt", ContentType: "text/plain", Data: []byte("x")},
	}
	if err := b.HandleMessage(ctx, groupMessage("evt-dup", "om-dup")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-dup"
	if err := b.ReplyArtifact(ctx, agentID, "art_dup", "u1"); err != nil {
		t.Fatalf("first: %v", err)
	}
	if err := b.ReplyArtifact(ctx, agentID, "art_dup", "u2"); err != nil {
		t.Fatalf("second: %v", err)
	}
	if _, err := b.FlushOutbox(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	files := sender.Files()
	if len(files) != 1 {
		t.Fatalf("files = %#v", files)
	}
}
