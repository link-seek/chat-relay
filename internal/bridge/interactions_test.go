package bridge

import (
	"context"
	"strings"
	"testing"

	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/store"
	"github.com/link-seek/chat-relay/internal/upstream"
)

func permissionInteraction(id string) upstream.Interaction {
	return upstream.Interaction{
		ID:      id,
		AgentID: "agt_launch:chat:oc-1:thread:om-1:evt-1",
		Kind:    "permission",
		State:   "open",
		Request: upstream.FormRequest{
			Title:   "Permission requested for run_command",
			Context: []upstream.ContextPair{{Label: "Command", Value: "rm -rf build"}},
			Questions: []upstream.Question{{
				Prompt:  "Allow this tool call?",
				Options: []upstream.QuestionOption{{Label: "Allow"}, {Label: "Deny", AllowsText: true}},
			}},
		},
	}
}

func TestReconcileSendsCardOncePerInteraction(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, _ := newOperatorBridge(t)

	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agents.interactions = []upstream.Interaction{permissionInteraction("int-1")}

	if err := b.ReconcileInteractions(ctx, permissionInteraction("int-1").AgentID); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	chats, cards := sender.Cards()
	if len(cards) != 1 || chats[0] != "oc-1" {
		t.Fatalf("cards = %d chats = %#v", len(cards), chats)
	}
	if !strings.Contains(cards[0], "Permission requested") || !strings.Contains(cards[0], "rm -rf build") {
		t.Fatalf("card content = %s", cards[0])
	}

	// Second sweep must not post the card again.
	if err := b.ReconcileInteractions(ctx, permissionInteraction("int-1").AgentID); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if _, again := sender.Cards(); len(again) != 1 {
		t.Fatalf("card re-sent: %d", len(again))
	}
}

func TestCardActionResolvesAndRefusesNonOperator(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newOperatorBridge(t)

	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := permissionInteraction("int-1").AgentID
	agents.interactions = []upstream.Interaction{permissionInteraction("int-1")}
	if err := b.ReconcileInteractions(ctx, agentID); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	action := chat.CardAction{
		EventID:    "card-evt-1",
		OperatorID: "ou_operator",
		Value: map[string]string{
			"interaction_id": "int-1",
			"agent_id":       agentID,
			"option":         "0",
		},
	}
	if err := b.HandleCardAction(ctx, action); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if len(agents.resolves) != 1 || agents.resolves[0] != "int-1" {
		t.Fatalf("resolves = %#v", agents.resolves)
	}

	refused := action
	refused.OperatorID = "ou_stranger"
	if err := b.HandleCardAction(ctx, refused); err != ErrNotOperator {
		t.Fatalf("expected ErrNotOperator, got %v", err)
	}
}

func TestCardActionConflictTreatedAsResolved(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newOperatorBridge(t)
	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := permissionInteraction("int-1").AgentID
	agents.resolveErr = &upstream.APIError{Status: 409, Code: "idempotency_key_conflict"}

	action := chat.CardAction{
		EventID:    "card-evt-2",
		OperatorID: "ou_operator",
		Value:      map[string]string{"interaction_id": "int-1", "agent_id": agentID, "option": "1", "text": "not on the build box"},
	}
	if err := b.HandleCardAction(ctx, action); err != nil {
		t.Fatalf("409 should be absorbed, got %v", err)
	}
}

func newOperatorBridge(t *testing.T) (*Bridge, *fakeAgents, *fakeSender, *store.Store) {
	t.Helper()
	b, agents, sender, st := newTestBridge(t)
	b.operators = []string{"ou_operator"}
	return b, agents, sender, st
}
