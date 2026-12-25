package bridge

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/link-seek/chat-relay/internal/store"
	"github.com/link-seek/chat-relay/internal/upstream"
)

func bindThread(t *testing.T, b *Bridge, st *store.Store, key, agentID, anchor string) {
	t.Helper()
	if err := st.Bind(context.Background(), key, agentID, "aprf_test"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if anchor != "" {
		if err := st.SetAnchor(context.Background(), key, anchor); err != nil {
			t.Fatalf("set anchor: %v", err)
		}
	}
}

func TestTopicTextReplyUsesAnchor(t *testing.T) {
	b, _, sender, st := newTestBridge(t)
	key := "chat:oc-1:thread:omt-A"
	bindThread(t, b, st, key, "agt_topic", "om-anchor")

	if err := b.Reply(context.Background(), "agt_topic", "hello", "u1"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}

	if len(sender.threadTexts) != 1 {
		t.Fatalf("thread texts = %#v, want 1", sender.threadTexts)
	}
	if sender.threadTexts[0].ReplyTo != "om-anchor" {
		t.Fatalf("reply_to = %q, want om-anchor", sender.threadTexts[0].ReplyTo)
	}
	if len(sender.sent) != 0 {
		t.Fatalf("plain sends = %#v, want none", sender.sent)
	}
}

func TestNormalGroupStillUsesPlainSend(t *testing.T) {
	b, _, sender, st := newTestBridge(t)
	key := "chat:oc-1"
	bindThread(t, b, st, key, "agt_group", "om-ignored")

	if err := b.Reply(context.Background(), "agt_group", "hello", "u1"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if len(sender.threadTexts) != 0 {
		t.Fatalf("thread texts = %#v, want none", sender.threadTexts)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("plain sends = %#v, want 1", sender.sent)
	}
}

func TestTopicFileReplyUsesAnchor(t *testing.T) {
	b, agents, sender, st := newTestBridge(t)
	key := "chat:oc-1:thread:omt-A"
	bindThread(t, b, st, key, "agt_topic", "om-anchor")
	agents.artifacts = map[string]upstream.ArtifactFile{
		"art_1": {Filename: "report.txt", ContentType: "text/plain", Data: []byte("data")},
	}
	if err := b.ReplyArtifact(context.Background(), "agt_topic", "art_1", "u1"); err != nil {
		t.Fatalf("reply artifact: %v", err)
	}
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if len(sender.threadFiles) != 1 {
		t.Fatalf("thread files = %#v, want 1", sender.threadFiles)
	}
	if sender.threadFiles[0].ReplyTo != "om-anchor" {
		t.Fatalf("file reply_to = %q, want om-anchor", sender.threadFiles[0].ReplyTo)
	}
}

func TestInboundThreadUpdatesAnchor(t *testing.T) {
	b, _, sender, st := newTestBridge(t)
	msg := groupMessage("evt-thread", "om-user")
	msg.ThreadID = "omt-A"
	if err := b.HandleMessage(context.Background(), msg); err != nil {
		t.Fatalf("handle: %v", err)
	}
	key := "chat:oc-1:thread:omt-A"
	agentID, ok, err := st.AgentFor(context.Background(), key)
	if err != nil || !ok {
		t.Fatalf("agent for key = %q, %v, %v", agentID, ok, err)
	}
	anchor, err := st.Anchor(context.Background(), key)
	if err != nil || anchor != "om-user" {
		t.Fatalf("anchor = %q, %v; want om-user", anchor, err)
	}
	if err := b.Reply(context.Background(), agentID, "answer", "u1"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if len(sender.threadTexts) != 1 || sender.threadTexts[0].ReplyTo != "om-user" {
		t.Fatalf("thread texts = %#v, want reply to om-user", sender.threadTexts)
	}
}

func TestScheduledThreadSetsOpeningAnchor(t *testing.T) {
	b, _, sender, st := newTestBridge(t)
	b.threads = &fakeThreads{id: "omt_sched"}
	s := Schedule{Name: "daily", ChatID: "oc-1", ProfileID: "aprf_sched", Opening: "日报", Task: "生成日报", Every: time.Hour}
	if err := b.RunScheduleOnce(context.Background(), s); err != nil {
		t.Fatalf("run schedule: %v", err)
	}
	key := "chat:oc-1:thread:omt_sched"
	anchor, err := st.Anchor(context.Background(), key)
	if err != nil {
		t.Fatalf("anchor: %v", err)
	}
	if anchor == "" {
		t.Fatal("schedule did not persist an opening message anchor")
	}
	if len(sender.sent) == 0 {
		t.Fatal("schedule did not send an opening message")
	}
	if anchor != sender.sent[len(sender.sent)-1] && anchor != "om-out" {
		t.Fatalf("anchor = %q, want the opening message id", anchor)
	}
}

func TestCustomPostMessageUsesAnchor(t *testing.T) {
	b, _, sender, st := newTestBridge(t)
	key := "chat:oc-1:thread:omt-A"
	bindThread(t, b, st, key, "agt_topic", "om-anchor")
	call := upstream.ToolCall{ID: "tc1", AgentID: "agt_topic", Name: "feishu_post_message", Input: map[string]any{"text": "hi"}}
	if err := b.processToolCall(context.Background(), call); err != nil {
		t.Fatalf("tool: %v", err)
	}
	if len(sender.threadTexts) != 1 || sender.threadTexts[0].ReplyTo != "om-anchor" {
		t.Fatalf("thread texts = %#v, want anchor reply", sender.threadTexts)
	}
}

func TestOutboxPayloadKeepsAnchor(t *testing.T) {
	b, _, sender, st := newTestBridge(t)
	key := "chat:oc-1:thread:omt-A"
	bindThread(t, b, st, key, "agt_topic", "om-anchor")
	if err := b.Reply(context.Background(), "agt_topic", "one", "u1"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	items, err := st.DueOutbox(context.Background(), b.now(), 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("outbox = %#v, %v", items, err)
	}
	if !strings.Contains(items[0].Payload, `"reply_to":"om-anchor"`) {
		t.Fatalf("payload = %s, want reply_to", items[0].Payload)
	}
	_ = sender
}

func TestBoundThreadReplyToBotAccepted(t *testing.T) {
	b, agents, _, st := newTestBridge(t)
	key := "chat:oc-1:thread:omt-A"
	bindThread(t, b, st, key, "agt_topic", "om-anchor")
	if err := st.RecordBotMessage(context.Background(), key, "om-bot-question"); err != nil {
		t.Fatalf("record bot: %v", err)
	}
	msg := groupMessage("evt-no-mention", "om-followup")
	msg.ThreadID = "omt-A"
	msg.Mentions = nil
	msg.ParentID = "om-bot-question"
	msg.Text = "当然还是这个主题啊"
	if err := b.HandleMessage(context.Background(), msg); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if got := len(agents.inputs); got != 1 {
		t.Fatalf("inputs = %d, want 1", got)
	}
	if _, err := st.Anchor(context.Background(), key); err != nil {
		t.Fatalf("anchor: %v", err)
	}
}

func TestBoundThreadReplyToHumanIgnored(t *testing.T) {
	b, agents, _, st := newTestBridge(t)
	key := "chat:oc-1:thread:omt-A"
	bindThread(t, b, st, key, "agt_topic", "om-anchor")
	if err := st.RecordBotMessage(context.Background(), key, "om-bot-question"); err != nil {
		t.Fatalf("record bot: %v", err)
	}
	msg := groupMessage("evt-human-reply", "om-human-followup")
	msg.ThreadID = "omt-A"
	msg.Mentions = nil
	msg.ParentID = "om-human-message"
	if err := b.HandleMessage(context.Background(), msg); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(agents.inputs) != 0 {
		t.Fatalf("inputs = %#v, want none", agents.inputs)
	}
}

func TestBoundThreadUnmentionedNonReplyIgnored(t *testing.T) {
	b, agents, _, st := newTestBridge(t)
	key := "chat:oc-1:thread:omt-A"
	bindThread(t, b, st, key, "agt_topic", "om-anchor")
	if err := st.RecordBotMessage(context.Background(), key, "om-bot-question"); err != nil {
		t.Fatalf("record bot: %v", err)
	}
	msg := groupMessage("evt-discussion", "om-discussion")
	msg.ThreadID = "omt-A"
	msg.Mentions = nil
	msg.ParentID = ""
	if err := b.HandleMessage(context.Background(), msg); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(agents.inputs) != 0 {
		t.Fatalf("inputs = %#v, want none", agents.inputs)
	}
}

func TestBotMessageScopeIsPerConversation(t *testing.T) {
	b, agents, _, st := newTestBridge(t)
	keyA := "chat:oc-1:thread:omt-A"
	keyB := "chat:oc-1:thread:omt-B"
	bindThread(t, b, st, keyA, "agt_topic", "om-anchor-a")
	bindThread(t, b, st, keyB, "agt_topic_b", "om-anchor-b")
	if err := st.RecordBotMessage(context.Background(), keyA, "om-bot-a"); err != nil {
		t.Fatalf("record bot: %v", err)
	}
	msg := groupMessage("evt-cross-thread", "om-x")
	msg.ThreadID = "omt-B"
	msg.Mentions = nil
	msg.ParentID = "om-bot-a"
	if err := b.HandleMessage(context.Background(), msg); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(agents.inputs) != 0 {
		t.Fatalf("inputs = %#v, want none", agents.inputs)
	}
}

func TestUnboundThreadRequiresMention(t *testing.T) {
	b, agents, _, _ := newTestBridge(t)
	msg := groupMessage("evt-unbound", "om-x")
	msg.ThreadID = "omt-new"
	msg.Mentions = nil
	msg.ParentID = ""
	if err := b.HandleMessage(context.Background(), msg); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if agents.launchCalls != 0 {
		t.Fatalf("launch calls = %d, want 0", agents.launchCalls)
	}
}

func TestBoundThreadMentionAcceptedWithoutParent(t *testing.T) {
	b, agents, _, st := newTestBridge(t)
	key := "chat:oc-1:thread:omt-A"
	bindThread(t, b, st, key, "agt_topic", "om-anchor")
	msg := groupMessage("evt-mention", "om-mention")
	msg.ThreadID = "omt-A"
	msg.ParentID = ""
	if err := b.HandleMessage(context.Background(), msg); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(agents.inputs) != 1 {
		t.Fatalf("inputs = %#v, want one", agents.inputs)
	}
}

func TestOutboxRecordsBotMessage(t *testing.T) {
	b, _, _, st := newTestBridge(t)
	key := "chat:oc-1:thread:omt-A"
	bindThread(t, b, st, key, "agt_topic", "om-anchor")
	if err := b.Reply(context.Background(), "agt_topic", "hello", "u1"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	ok, err := st.IsBotMessage(context.Background(), key, "om-thread-text")
	if err != nil || !ok {
		t.Fatalf("is bot message = %v, %v; want true", ok, err)
	}
}
