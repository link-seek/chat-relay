package store

import (
	"context"
	"testing"
)

func TestPendingLaunchLifecycle(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	if _, ok, err := s.PendingLaunch(ctx, "chat:oc-1"); err != nil || ok {
		t.Fatalf("initial pending = %v,%v", ok, err)
	}
	rec := PendingLaunch{Conversation: "chat:oc-1", ChatID: "oc-1", Text: "hello", ActorTenant: "t", ActorUser: "u1", EventID: "evt-1", MessageID: "om-1", Attachments: `[{"Kind":"image","Key":"img_1"}]`, ExpiresAt: 100}
	if err := s.SavePendingLaunch(ctx, rec); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, ok, err := s.PendingLaunch(ctx, "chat:oc-1")
	if err != nil || !ok || got.Text != "hello" || got.EventID != "evt-1" || got.MessageID != "om-1" || got.Attachments == "" || got.ExpiresAt != 100 {
		t.Fatalf("lookup = %#v,%v,%v", got, ok, err)
	}
	if err := s.DeletePendingLaunch(ctx, "chat:oc-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok, err := s.PendingLaunch(ctx, "chat:oc-1"); err != nil || ok {
		t.Fatalf("after delete = %v,%v", ok, err)
	}
}
