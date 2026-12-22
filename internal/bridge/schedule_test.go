package bridge

import (
	"context"
	"testing"
	"time"
)

type fakeThreads struct {
	id string
}

func (f *fakeThreads) MessageThread(_ context.Context, _ string) (string, error) { return f.id, nil }

func TestRunScheduleOnceLaunchesAndBinds(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, st := newTestBridge(t)
	b.threads = &fakeThreads{id: "omt_schedule"}
	s := Schedule{Name: "daily", ChatID: "oc-topic", ProfileID: "aprf_sched", Opening: "日报", Task: "生成日报", Every: time.Hour}
	if err := b.RunScheduleOnce(ctx, s); err != nil {
		t.Fatalf("schedule: %v", err)
	}
	_, texts := sender.Sent()
	if len(texts) != 1 || texts[0] != "日报" {
		t.Fatalf("opening = %#v", texts)
	}
	if agents.launchCalls != 1 || agents.launches[0].ProfileID != "aprf_sched" || agents.launches[0].Text != "生成日报" {
		t.Fatalf("launches = %#v", agents.launches)
	}
	agent, ok, err := st.AgentFor(ctx, "chat:oc-topic:thread:omt_schedule")
	if err != nil || !ok || agent == "" {
		t.Fatalf("binding = %q,%v,%v", agent, ok, err)
	}
}

func TestRunScheduleRequiresThreadReader(t *testing.T) {
	b, _, _, _ := newTestBridge(t)
	if err := b.RunScheduleOnce(context.Background(), Schedule{Name: "x", ChatID: "oc", ProfileID: "p", Task: "t"}); err == nil {
		t.Fatal("expected thread reader error")
	}
}
