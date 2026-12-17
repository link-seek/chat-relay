package bridge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/link-seek/chat-relay/internal/chat"
)

func TestProfileSelectionCardThenLaunch(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, st := newTestBridge(t)
	b.profiles = []ProfileOption{{Name: "chat", ID: "aprf_chat"}, {Name: "research", ID: "aprf_research"}}
	b.operators = []string{"ou_operator"}

	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if agents.launchCalls != 0 {
		t.Fatalf("launch happened before profile choice: %d", agents.launchCalls)
	}
	_, cards := sender.Cards()
	if len(cards) != 1 {
		t.Fatalf("selection cards = %d, want 1", len(cards))
	}
	if !strings.Contains(cards[0], "select_profile") || !strings.Contains(cards[0], "aprf_research") {
		t.Fatalf("selection card missing choices: %s", cards[0])
	}

	action := chat.CardAction{
		EventID:    "card-1",
		OperatorID: "ou_operator",
		Value: map[string]string{
			"action":       "select_profile",
			"conversation": "chat:oc-1",
			"profile_id":   "aprf_research",
		},
	}
	if err := b.HandleCardAction(ctx, action); err != nil {
		t.Fatalf("select profile: %v", err)
	}
	if agents.launchCalls != 1 {
		t.Fatalf("launch calls = %d, want 1", agents.launchCalls)
	}
	if agents.launches[0].ProfileID != "aprf_research" {
		t.Fatalf("profile = %q, want aprf_research", agents.launches[0].ProfileID)
	}
	agent, ok, err := st.AgentFor(ctx, "chat:oc-1")
	if err != nil || !ok || agent == "" {
		t.Fatalf("binding missing after selection: %q %v %v", agent, ok, err)
	}
	if _, exists, err := st.PendingLaunch(ctx, "chat:oc-1"); err != nil || exists {
		t.Fatalf("pending launch survived selection: exists=%v err=%v", exists, err)
	}
}

func TestProfileSelectionExpires(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newTestBridge(t)
	b.profiles = []ProfileOption{{Name: "chat", ID: "aprf_chat"}, {Name: "research", ID: "aprf_research"}}
	b.operators = []string{"ou_operator"}

	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("handle message: %v", err)
	}
	b.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	action := chat.CardAction{
		EventID:    "card-2",
		OperatorID: "ou_operator",
		Value: map[string]string{
			"action":       "select_profile",
			"conversation": "chat:oc-1",
			"profile_id":   "aprf_research",
		},
	}
	if err := b.HandleCardAction(ctx, action); !errors.Is(err, ErrSelectionExpired) {
		t.Fatalf("expected ErrSelectionExpired, got %v", err)
	}
	if agents.launchCalls != 0 {
		t.Fatalf("expired selection launched an agent: %d", agents.launchCalls)
	}
}

func TestProfileSelectionRejectsStrangerAndUnknownProfile(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newTestBridge(t)
	b.profiles = []ProfileOption{{Name: "chat", ID: "aprf_chat"}, {Name: "research", ID: "aprf_research"}}
	b.operators = []string{"ou_operator"}
	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("handle message: %v", err)
	}

	stranger := chat.CardAction{
		OperatorID: "ou_stranger",
		Value: map[string]string{
			"action":       "select_profile",
			"conversation": "chat:oc-1",
			"profile_id":   "aprf_research",
		},
	}
	if err := b.HandleCardAction(ctx, stranger); !errors.Is(err, ErrNotOperator) {
		t.Fatalf("stranger error = %v, want ErrNotOperator", err)
	}

	unknown := stranger
	unknown.OperatorID = "ou_operator"
	unknown.Value = map[string]string{
		"action":       "select_profile",
		"conversation": "chat:oc-1",
		"profile_id":   "aprf_unknown",
	}
	if err := b.HandleCardAction(ctx, unknown); err == nil {
		t.Fatal("unknown profile accepted")
	}
	if agents.launchCalls != 0 {
		t.Fatalf("rejected selections launched an agent: %d", agents.launchCalls)
	}
}
