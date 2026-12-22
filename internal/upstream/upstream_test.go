package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := New(Options{
		BaseURL:   srv.URL,
		OrgID:     "org1",
		ProjectID: "proj1",
		Token:     "tok",
		Timeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return c
}

func TestNewValidatesOptions(t *testing.T) {
	if _, err := New(Options{BaseURL: "https://x", OrgID: "o", ProjectID: "p"}); err == nil {
		t.Fatal("expected error without token")
	}
}

type capture struct {
	method  string
	path    string
	query   string
	headers http.Header
	body    map[string]any
}

func capturingServer(t *testing.T, got *capture, status int, response string) *Client {
	t.Helper()
	return newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		got.method = r.Method
		got.path = r.URL.Path
		got.query = r.URL.RawQuery
		got.headers = r.Header.Clone()
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &got.body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	})
}

func TestLaunchSendsIdempotencyAndActor(t *testing.T) {
	var got capture
	c := capturingServer(t, &got, http.StatusCreated, `{"agent":{"id":"agt_1","name":"relay"}}`)

	agent, err := c.Launch(context.Background(), LaunchRequest{
		ProfileID:      "aprf_1",
		Name:           "relay",
		Text:           "hello",
		Actor:          Actor{TenantID: "chat", UserID: "u1"},
		IdempotencyKey: "launch:dm:1:evt-1",
	})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if agent.ID != "agt_1" {
		t.Fatalf("agent id = %q", agent.ID)
	}

	if got.method != http.MethodPost || got.path != "/orgs/org1/projects/proj1/agents" {
		t.Fatalf("request = %s %s", got.method, got.path)
	}
	if h := got.headers.Get("Authorization"); h != "Bearer tok" {
		t.Fatalf("authorization = %q", h)
	}
	if h := got.headers.Get("Idempotency-Key"); h != "launch:dm:1:evt-1" {
		t.Fatalf("idempotency key = %q", h)
	}

	if profile, _ := got.body["profile"].(string); profile != "aprf_1" {
		t.Fatalf("profile = %v", got.body["profile"])
	}
	initial, ok := got.body["initial_input"].(map[string]any)
	if !ok {
		t.Fatalf("initial_input missing: %#v", got.body)
	}
	blocks, ok := initial["content_blocks"].([]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("content blocks = %#v", initial["content_blocks"])
	}
	block, ok := blocks[0].(map[string]any)
	if !ok || block["type"] != "text" || block["text"] != "hello" {
		t.Fatalf("block = %#v", blocks[0])
	}
	actor, ok := initial["actor"].(map[string]any)
	if !ok || actor["provider_tenant_id"] != "chat" || actor["provider_user_id"] != "u1" {
		t.Fatalf("actor = %#v", initial["actor"])
	}
}

func TestLaunchRejectsMissingAgent(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	})
	if _, err := c.Launch(context.Background(), LaunchRequest{ProfileID: "p", Text: "t"}); err == nil {
		t.Fatal("expected error for empty agent id")
	}
}

func TestSendInputConflictIsVisible(t *testing.T) {
	var got capture
	c := capturingServer(t, &got, http.StatusConflict, `{"code":"idempotency_key_conflict","error":"different payload"}`)

	err := c.SendInput(context.Background(), "agt_1", "hi", Actor{TenantID: "chat", UserID: "u1"}, "input:evt-2")
	if err == nil {
		t.Fatal("expected conflict error")
	}
	if !IsStatus(err, http.StatusConflict) {
		t.Fatalf("not a 409: %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "idempotency_key_conflict" {
		t.Fatalf("error payload missing: %v", err)
	}
	if got.path != "/orgs/org1/projects/proj1/agents/agt_1/inputs" {
		t.Fatalf("path = %s", got.path)
	}
	if key := got.headers.Get("Idempotency-Key"); key != "input:evt-2" {
		t.Fatalf("idempotency key = %q", key)
	}
}

func TestEventsText(t *testing.T) {
	var got capture
	c := capturingServer(t, &got, http.StatusOK, `{"data":[
		{"sequence":10,"event_kind":"agent_input","content_blocks":[{"type":"text","text":"ask"}]},
		{"sequence":11,"event_kind":"model_output","content_blocks":[{"type":"text","text":"ans"}]}
	]}`)

	events, err := c.Events(context.Background(), "agt_1", 9, 10)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	if len(events) != 2 || events[1].Sequence != 11 || events[1].Text() != "ans" {
		t.Fatalf("events = %#v", events)
	}
	if !strings.Contains(got.query, "after_sequence=9") {
		t.Fatalf("query = %q", got.query)
	}
}

func TestOpenInteractionsParsesForm(t *testing.T) {
	var got capture
	c := capturingServer(t, &got, http.StatusOK, `{"data":[{
		"id":"int_1","agent_id":"agt_1","interaction_kind":"permission","state":"open",
		"request":{"title":"Permission requested for run_command",
			"context":[{"label":"Command","value":"rm -rf build"}],
			"questions":[{"prompt":"Allow?","options":[{"label":"Allow"},{"label":"Deny","allows_text":true}]}]}
	}]}`)

	items, err := c.OpenInteractions(context.Background(), "agt_1")
	if err != nil {
		t.Fatalf("interactions: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	req := items[0].Request
	if req.Title != "Permission requested for run_command" {
		t.Fatalf("title = %q", req.Title)
	}
	if len(req.Context) != 1 || req.Context[0].Value != "rm -rf build" {
		t.Fatalf("context = %#v", req.Context)
	}
	if len(req.Questions) != 1 || len(req.Questions[0].Options) != 2 {
		t.Fatalf("questions = %#v", req.Questions)
	}
	if !req.Questions[0].Options[1].AllowsText {
		t.Fatalf("deny must allow text")
	}
	if !strings.Contains(got.query, "state=open") || !strings.Contains(got.query, "include_subagents=true") {
		t.Fatalf("query = %q", got.query)
	}
}

func TestResolveSendsAnswersAndDetectsConflict(t *testing.T) {
	var got capture
	c := capturingServer(t, &got, http.StatusOK, `{"id":"int_1","state":"resolved"}`)

	if _, err := c.Resolve(context.Background(), "agt_1", "int_1",
		[]Answer{{OptionIndices: []int{1}, Text: "not on build box"}},
		Actor{TenantID: "chat", UserID: "u1"}); err != nil {
		t.Fatalf("resolve: %v", err)
	}

	if got.path != "/orgs/org1/projects/proj1/agents/agt_1/interactions/int_1/resolve" {
		t.Fatalf("path = %s", got.path)
	}
	answers, ok := got.body["answers"].([]any)
	if !ok || len(answers) != 1 {
		t.Fatalf("answers = %#v", got.body["answers"])
	}
	answer, ok := answers[0].(map[string]any)
	if !ok {
		t.Fatalf("answer shape = %#v", answers[0])
	}
	indices, ok := answer["option_indices"].([]any)
	if !ok || len(indices) != 1 || indices[0].(float64) != 1 {
		t.Fatalf("option indices = %#v", answer["option_indices"])
	}
	if text, _ := answer["text"].(string); text != "not on build box" {
		t.Fatalf("answer text = %v", answer["text"])
	}
	actor, ok := got.body["actor"].(map[string]any)
	if !ok || actor["provider_user_id"] != "u1" {
		t.Fatalf("actor = %#v", got.body["actor"])
	}

	var conflict capture
	conflictClient := capturingServer(t, &conflict, http.StatusConflict,
		`{"code":"idempotency_key_conflict","error":"already answered"}`)
	_, err := conflictClient.Resolve(context.Background(), "agt_1", "int_1",
		[]Answer{{OptionIndices: []int{0}}}, Actor{TenantID: "chat", UserID: "u2"})
	if err == nil || !IsStatus(err, http.StatusConflict) {
		t.Fatalf("expected 409, got %v", err)
	}
}

func TestStreamParsesFramesAndResumes(t *testing.T) {
	var lastEventID string
	var gotPath string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		lastEventID = r.Header.Get("Last-Event-ID")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		frames := []string{
			": heartbeat\n\n",
			"event: model_output_delta\ndata: {\"event\":{\"kind\":\"text_delta\",\"delta\":\"Hel\"}}\n\n",
			"event: model_output\nid: 12\ndata: {\"sequence\":12,\"event_kind\":\"model_output\",\"content_blocks\":[{\"type\":\"text\",\"text\":\"Hello\"}]}\n\n",
		}
		for _, f := range frames {
			_, _ = fmt.Fprint(w, f)
			if flusher != nil {
				flusher.Flush()
			}
		}
	})

	stream, err := c.Stream(context.Background(), "agt_1", 11)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	defer stream.Close()

	if gotPath != "/orgs/org1/projects/proj1/agents/agt_1/events/stream" {
		t.Fatalf("path = %s", gotPath)
	}
	if lastEventID != "11" {
		t.Fatalf("Last-Event-ID = %q", lastEventID)
	}

	first, err := stream.Next()
	if err != nil {
		t.Fatalf("first frame: %v", err)
	}
	if first.Event != "model_output_delta" || !strings.Contains(first.Data, "Hel") {
		t.Fatalf("first frame = %#v", first)
	}
	second, err := stream.Next()
	if err != nil {
		t.Fatalf("second frame: %v", err)
	}
	if second.Event != "model_output" || second.ID != "12" {
		t.Fatalf("second frame = %#v", second)
	}
	if _, err := stream.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}
}

func TestEventTextIgnoresReasoningBlocks(t *testing.T) {
	event := Event{Blocks: []TextBlock{
		{Type: "reasoning", Text: "secret chain of thought"},
		{Type: "text", Text: "最终回答"},
		{Type: "tool_call", Text: ""},
	}}
	if got := event.Text(); got != "最终回答" {
		t.Fatalf("Text() = %q, want only the text block", got)
	}
}

func TestAllInteractionsRequestsAllStatesIncludingSubagents(t *testing.T) {
	var got capture
	c := capturingServer(t, &got, http.StatusOK, `{"data":[{"id":"int_1","agent_id":"agt_sub","state":"resolved"}]}`)
	items, err := c.AllInteractions(context.Background(), "agt_1")
	if err != nil {
		t.Fatalf("all interactions: %v", err)
	}
	if len(items) != 1 || items[0].State != "resolved" || items[0].AgentID != "agt_sub" {
		t.Fatalf("items = %#v", items)
	}
	if got.path != "/orgs/org1/projects/proj1/agents/agt_1/interactions" {
		t.Fatalf("path = %s", got.path)
	}
	if !strings.Contains(got.query, "include_subagents=true") || strings.Contains(got.query, "state=open") {
		t.Fatalf("query = %q", got.query)
	}
}

func TestReadyToolCallsAndSubmitResult(t *testing.T) {
	var paths []string
	var methods []string
	var submit map[string]any
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		methods = append(methods, r.Method)
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&submit)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"tool_call":{"id":"tcl_1","state":"completed"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"tcl_1","agent_id":"agt_1","name":"feishu_post_message","type":"custom","state":"ready","input":{"text":"hi"}}]}`))
	})

	calls, err := c.ReadyToolCalls(context.Background())
	if err != nil || len(calls) != 1 || calls[0].Name != "feishu_post_message" || calls[0].Input["text"] != "hi" {
		t.Fatalf("calls = %#v err=%v", calls, err)
	}
	if err := c.SubmitToolCallResult(context.Background(), "agt_1", "tcl_1", ToolResult{
		Outcome:       "succeeded",
		ContentBlocks: []Block{{Type: "text", Text: "sent"}},
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(paths) != 2 || methods[0] != http.MethodGet || methods[1] != http.MethodPost {
		t.Fatalf("requests = %#v %#v", methods, paths)
	}
	if !strings.Contains(paths[0], "/tool-calls") || !strings.Contains(paths[1], "/agents/agt_1/tool-calls/tcl_1/result") {
		t.Fatalf("paths = %#v", paths)
	}
	if submit["outcome"] != "succeeded" {
		t.Fatalf("submit = %#v", submit)
	}
}
