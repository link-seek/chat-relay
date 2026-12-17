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
		AgentID: "agt_launch:chat:oc-1:evt-1",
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

func TestCardActionForwardsFreeTextReasonFromForm(t *testing.T) {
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
		EventID:    "card-form-1",
		OperatorID: "ou_operator",
		Value: map[string]string{
			"interaction_id": "int-1",
			"agent_id":       agentID,
			"option":         "1",
			"question":       "0",
		},
		FormValue: map[string]string{"reason_0": "not on the build box"},
	}
	cardJSON, err := b.HandleCardActionCard(ctx, action)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(agents.resolvedAnswers) != 1 {
		t.Fatalf("resolved answers = %#v", agents.resolvedAnswers)
	}
	answer := agents.resolvedAnswers[0]
	if len(answer.OptionIndices) != 1 || answer.OptionIndices[0] != 1 || answer.Text != "not on the build box" {
		t.Fatalf("answer = %#v", answer)
	}
	if !strings.Contains(cardJSON, "已拒绝") || !strings.Contains(cardJSON, "not on the build box") {
		t.Fatalf("resolved card missing decision/reason: %s", cardJSON)
	}
	if strings.Contains(cardJSON, `"behaviors"`) || strings.Contains(cardJSON, `"tag":"button"`) {
		t.Fatalf("resolved card still interactive: %s", cardJSON)
	}
}

func TestDashboardAnswerRefreshesCardAndOldClickIsReadOnly(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, st := newOperatorBridge(t)
	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	item := permissionInteraction("int-1")
	agentID := item.AgentID
	agents.interactions = []upstream.Interaction{item}
	if err := b.ReconcileInteractions(ctx, agentID); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	// The dashboard resolves it first: the open list is empty but all states reports resolved.
	resolved := item
	resolved.State = "resolved"
	agents.interactions = nil
	agents.allInteractions = []upstream.Interaction{resolved}
	if err := b.ReconcileInteractions(ctx, agentID); err != nil {
		t.Fatalf("refresh reconcile: %v", err)
	}
	updates := sender.Updates()
	if len(updates) != 1 || updates[0].MessageID != "om-card-1" {
		t.Fatalf("card updates = %#v", updates)
	}
	if !strings.Contains(updates[0].CardJSON, "已处理（只读）") || strings.Contains(updates[0].CardJSON, `"behaviors"`) {
		t.Fatalf("refreshed card = %s", updates[0].CardJSON)
	}
	if rec, ok, err := st.Interaction(ctx, "int-1"); err != nil || !ok || rec.State != "resolved" {
		t.Fatalf("cached interaction = %#v,%v,%v", rec, ok, err)
	}

	// Clicking the old card afterwards gets 409 and returns the read-only refreshed card.
	agents.resolveErr = &upstream.APIError{Status: 409, Code: "idempotency_key_conflict"}
	action := chat.CardAction{
		EventID:    "card-stale",
		OperatorID: "ou_operator",
		Value: map[string]string{
			"interaction_id": "int-1",
			"agent_id":       agentID,
			"option":         "0",
		},
	}
	cardJSON, err := b.HandleCardActionCard(ctx, action)
	if err != nil {
		t.Fatalf("stale click: %v", err)
	}
	if !strings.Contains(cardJSON, "已处理（只读）") {
		t.Fatalf("stale click card = %s", cardJSON)
	}
	if strings.Contains(cardJSON, `"behaviors"`) || strings.Contains(cardJSON, `"tag":"button"`) {
		t.Fatalf("stale click card still interactive: %s", cardJSON)
	}
}

func TestCanceledInteractionClosesCardReadOnly(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, st := newOperatorBridge(t)
	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	item := permissionInteraction("int-1")
	agentID := item.AgentID
	agents.interactions = []upstream.Interaction{item}
	if err := b.ReconcileInteractions(ctx, agentID); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	canceled := item
	canceled.State = "canceled"
	agents.interactions = nil
	agents.allInteractions = []upstream.Interaction{canceled}
	if err := b.ReconcileInteractions(ctx, agentID); err != nil {
		t.Fatalf("canceled reconcile: %v", err)
	}
	updates := sender.Updates()
	if len(updates) != 1 {
		t.Fatalf("updates = %#v", updates)
	}
	if !strings.Contains(updates[0].CardJSON, "已取消（只读）") || strings.Contains(updates[0].CardJSON, `"tag":"button"`) {
		t.Fatalf("canceled card = %s", updates[0].CardJSON)
	}
	if rec, ok, err := st.Interaction(ctx, "int-1"); err != nil || !ok || rec.State != "canceled" {
		t.Fatalf("cached state = %#v,%v,%v", rec, ok, err)
	}
}

func TestCardActionRecordsOperatorAsActor(t *testing.T) {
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
		EventID:    "card-actor",
		OperatorID: "ou_operator",
		Value: map[string]string{
			"interaction_id": "int-1",
			"agent_id":       agentID,
			"option":         "0",
		},
	}
	if err := b.HandleCardAction(ctx, action); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(agents.resolveActors) != 1 {
		t.Fatalf("actors = %#v", agents.resolveActors)
	}
	actor := agents.resolveActors[0]
	if actor.TenantID != "chat-tenant" || actor.UserID != "ou_operator" {
		t.Fatalf("actor = %#v, want tenant chat-tenant and clicking operator", actor)
	}
}
