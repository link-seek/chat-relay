package bridge

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/link-seek/chat-relay/internal/upstream"
)

// Schedule is one recurring thread/agent job.
type Schedule struct {
	Name      string
	ChatID    string
	ProfileID string
	Opening   string
	Task      string
	Every     time.Duration
}

// RunScheduler starts one goroutine loop for the configured schedules.
func (b *Bridge) RunScheduler(ctx context.Context, schedules []Schedule) error {
	if len(schedules) == 0 {
		return nil
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	next := make(map[string]time.Time, len(schedules))
	for {
		now := b.now()
		for _, schedule := range schedules {
			if schedule.Every <= 0 {
				continue
			}
			due, ok := next[schedule.Name]
			if !ok {
				due = now
			}
			if !now.Before(due) {
				next[schedule.Name] = now.Add(schedule.Every)
				if err := b.RunScheduleOnce(ctx, schedule); err != nil && ctx.Err() == nil {
					b.log.Error("scheduled thread failed", "schedule", schedule.Name, "error", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// RunScheduleOnce creates a thread root, launches the selected profile and binds the
// thread to the new agent. It is exported for tests and manual recovery.
func (b *Bridge) RunScheduleOnce(ctx context.Context, schedule Schedule) error {
	if schedule.ChatID == "" || schedule.ProfileID == "" || schedule.Task == "" {
		return fmt.Errorf("schedule %q missing chat/profile/task", schedule.Name)
	}
	if b.threads == nil {
		return fmt.Errorf("schedule %q: thread reader not configured", schedule.Name)
	}
	opening := schedule.Opening
	if opening == "" {
		opening = "Scheduled task: " + schedule.Name
	}
	uuid := "sched:" + schedule.Name + ":" + strconv.FormatInt(b.now().Unix(), 10)
	messageID, err := b.sender.SendText(ctx, schedule.ChatID, opening, uuid)
	if err != nil {
		return fmt.Errorf("send opening: %w", err)
	}
	threadID, err := b.threads.MessageThread(ctx, messageID)
	if err != nil {
		return fmt.Errorf("resolve thread: %w", err)
	}
	key := "chat:" + schedule.ChatID + ":thread:" + threadID
	agent, err := b.agents.Launch(ctx, upstream.LaunchRequest{
		ProfileID:      schedule.ProfileID,
		Name:           agentName(key),
		Text:           schedule.Task,
		Actor:          upstream.Actor{TenantID: b.tenantID, UserID: "relay-scheduler"},
		IdempotencyKey: "schedule:" + schedule.Name + ":" + strconv.FormatInt(b.now().Unix(), 10),
	})
	if err != nil {
		return fmt.Errorf("launch scheduled agent: %w", err)
	}
	if err := b.store.Bind(ctx, key, agent.ID, schedule.ProfileID); err != nil {
		return fmt.Errorf("bind scheduled conversation: %w", err)
	}
	if b.onAgent != nil {
		b.onAgent(agent.ID)
	}
	b.log.Info("scheduled thread started",
		"schedule", schedule.Name, "conversation", key, "agent_id", agent.ID, "thread_id", threadID)
	return nil
}
