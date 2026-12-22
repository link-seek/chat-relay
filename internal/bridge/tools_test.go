package bridge

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/upstream"
)

func TestToolWorkerPostMessage(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, st := newTestBridge(t)
	if err := st.Bind(ctx, "dm:oc-tool", "agt_tool", "aprf"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	agents.readyCalls = []upstream.ToolCall{{
		ID: "tcl_msg", AgentID: "agt_tool", Name: "feishu_post_message",
		Input: map[string]any{"text": "hello from tool"},
	}}
	processed, err := b.ProcessToolCalls(ctx)
	if err != nil || processed != 1 {
		t.Fatalf("process = %d,%v", processed, err)
	}
	_, texts := sender.Sent()
	if len(texts) != 1 || texts[0] != "hello from tool" {
		t.Fatalf("texts = %#v", texts)
	}
	if len(agents.toolResultCalls) != 1 || agents.toolResultCalls[0].Outcome != "succeeded" {
		t.Fatalf("result = %#v", agents.toolResultCalls)
	}
	if !strings.Contains(agents.toolResultCalls[0].ContentBlocks[0].Text, "om-out") {
		t.Fatalf("result text = %#v", agents.toolResultCalls[0].ContentBlocks)
	}
}

func TestToolWorkerPostFile(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, st := newTestBridge(t)
	if err := st.Bind(ctx, "dm:oc-tool", "agt_tool", "aprf"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	agents.artifacts = map[string]upstream.ArtifactFile{
		"art_tool": {Filename: "report.pdf", ContentType: "application/pdf", Data: []byte("%PDF")},
	}
	agents.readyCalls = []upstream.ToolCall{{
		ID: "tcl_file", AgentID: "agt_tool", Name: "feishu_post_file",
		Input: map[string]any{"artifact_id": "art_tool"},
	}}
	if _, err := b.ProcessToolCalls(ctx); err != nil {
		t.Fatalf("process: %v", err)
	}
	files := sender.Files()
	if len(files) != 1 || files[0].Filename != "report.pdf" || string(files[0].Data) != "%PDF" {
		t.Fatalf("files = %#v", files)
	}
	if len(agents.toolResultCalls) != 1 || agents.toolResultCalls[0].Outcome != "succeeded" {
		t.Fatalf("result = %#v", agents.toolResultCalls)
	}
}

func TestToolWorkerFetchHistoryFile(t *testing.T) {
	ctx := context.Background()
	b, agents, _, st := newTestBridge(t)
	if err := st.Bind(ctx, "dm:oc-tool", "agt_tool", "aprf"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	b.files = &fakeDownloader{resources: map[string]chat.Resource{
		"file_1": {Filename: "old.txt", ContentType: "text/plain", Data: []byte("history")},
	}}
	agents.readyCalls = []upstream.ToolCall{{
		ID: "tcl_fetch", AgentID: "agt_tool", Name: "feishu_fetch_file",
		Input: map[string]any{"message_id": "om-old", "file_key": "file_1", "kind": "file"},
	}}
	if _, err := b.ProcessToolCalls(ctx); err != nil {
		t.Fatalf("process: %v", err)
	}
	if len(agents.toolResultCalls) != 1 {
		t.Fatalf("result = %#v", agents.toolResultCalls)
	}
	blocks := agents.toolResultCalls[0].ContentBlocks
	if agents.toolResultCalls[0].Outcome != "succeeded" || len(blocks) != 2 || blocks[1].Type != "media" {
		t.Fatalf("blocks = %#v", blocks)
	}
	data, err := base64.StdEncoding.DecodeString(blocks[1].Data)
	if err != nil || string(data) != "history" || blocks[1].Filename != "old.txt" {
		t.Fatalf("media = %#v err=%v", blocks[1], err)
	}
}

func TestToolWorkerUnknownToolReturnsFailure(t *testing.T) {
	ctx := context.Background()
	b, agents, _, st := newTestBridge(t)
	if err := st.Bind(ctx, "dm:oc-tool", "agt_tool", "aprf"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	agents.readyCalls = []upstream.ToolCall{{ID: "tcl_bad", AgentID: "agt_tool", Name: "no_such_tool"}}
	if _, err := b.ProcessToolCalls(ctx); err != nil {
		t.Fatalf("process: %v", err)
	}
	if len(agents.toolResultCalls) != 1 || agents.toolResultCalls[0].Outcome != "failed" {
		t.Fatalf("result = %#v", agents.toolResultCalls)
	}
}

func TestToolWorkerNoConversationFailsTool(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newTestBridge(t)
	agents.readyCalls = []upstream.ToolCall{{
		ID: "tcl_unbound", AgentID: "agt_unbound", Name: "feishu_post_message",
		Input: map[string]any{"text": "nope"},
	}}
	if _, err := b.ProcessToolCalls(ctx); err != nil {
		t.Fatalf("process: %v", err)
	}
	if len(agents.toolResultCalls) != 1 || agents.toolResultCalls[0].Outcome != "failed" {
		t.Fatalf("result = %#v", agents.toolResultCalls)
	}
}

func TestToolWorkerDoesNotDuplicateClaimedArtifact(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, st := newTestBridge(t)
	if err := st.Bind(ctx, "dm:oc-tool", "agt_tool", "aprf"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if claimed, err := st.ClaimArtifact(ctx, "oc-tool", "art_tool"); err != nil || !claimed {
		t.Fatalf("seed claim = %v,%v", claimed, err)
	}
	agents.artifacts = map[string]upstream.ArtifactFile{
		"art_tool": {Filename: "dup.txt", ContentType: "text/plain", Data: []byte("x")},
	}
	agents.readyCalls = []upstream.ToolCall{{
		ID: "tcl_dup", AgentID: "agt_tool", Name: "feishu_post_file",
		Input: map[string]any{"artifact_id": "art_tool"},
	}}
	if _, err := b.ProcessToolCalls(ctx); err != nil {
		t.Fatalf("process: %v", err)
	}
	if files := sender.Files(); len(files) != 0 {
		t.Fatalf("duplicate file sent: %#v", files)
	}
	if len(agents.toolResultCalls) != 1 || agents.toolResultCalls[0].Outcome != "succeeded" ||
		!strings.Contains(agents.toolResultCalls[0].ContentBlocks[0].Text, "already delivered") {
		t.Fatalf("result = %#v", agents.toolResultCalls)
	}
}
