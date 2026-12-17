package bridge

import (
	"context"
	"strings"
	"testing"

	"github.com/link-seek/chat-relay/internal/upstream"
)

func TestReconcileUsesInteractionAgentForSubagentCard(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, _ := newOperatorBridge(t)

	if err := b.HandleMessage(ctx, groupMessage("evt-1", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	parent := "agt_launch:chat:oc-1:evt-1"
	item := permissionInteraction("int_sub")
	item.AgentID = "agt_sub"
	agents.interactions = []upstream.Interaction{item}

	if err := b.ReconcileInteractions(ctx, parent); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	_, cards := sender.Cards()
	if len(cards) != 1 {
		t.Fatalf("cards = %d, want 1", len(cards))
	}
	if !strings.Contains(cards[0], "agt_sub") {
		t.Fatalf("card does not carry the interaction's own agent id: %s", cards[0])
	}
}
