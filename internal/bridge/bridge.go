// Package bridge owns the routing rules: which conversation maps to which agent, what
// gets deduplicated, and what the agent platform is told. It depends on interfaces so
// transports can be swapped without touching these rules.
package bridge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/store"
	"github.com/link-seek/chat-relay/internal/upstream"
)

// AgentClient is the subset of the upstream client the bridge needs.
type AgentClient interface {
	Launch(ctx context.Context, req upstream.LaunchRequest) (upstream.Agent, error)
	SendInput(ctx context.Context, agentID, text string, actor upstream.Actor, idempotencyKey string) error
	OpenInteractions(ctx context.Context, agentID string) ([]upstream.Interaction, error)
	Resolve(ctx context.Context, agentID, interactionID string, answers []upstream.Answer, actor upstream.Actor) (upstream.Interaction, error)
}

// Sender posts messages back to the chat platform.
type Sender interface {
	SendText(ctx context.Context, chatID, text, uuid string) (string, error)
	SendCard(ctx context.Context, chatID, cardJSON, uuid string) (string, error)
}

// Options wires the bridge.
type Options struct {
	Store     *store.Store
	Agents    AgentClient
	Sender    Sender
	Streamer  Streamer
	ProfileID string
	// TenantID is recorded as the actor's provider tenant on every inbound message.
	TenantID string
	// OperatorIDs is the allowlist of users allowed to answer interaction cards.
	OperatorIDs []string
	// OnAgentRegistered is called with each newly bound agent id, so the caller can
	// start a stream worker for it.
	OnAgentRegistered func(agentID string)
	Logger   *slog.Logger
}

// Bridge routes inbound chat messages to agents.
type Bridge struct {
	store     *store.Store
	agents    AgentClient
	sender    Sender
	streamer  Streamer
	profileID string
	tenantID  string
	operators []string
	onAgent   func(string)
	log       *slog.Logger
	backoff   time.Duration
}

// New validates the wiring and returns a bridge.
func New(opts Options) (*Bridge, error) {
	if opts.Store == nil || opts.Agents == nil || opts.Sender == nil {
		return nil, errors.New("bridge: store, agents and sender are required")
	}
	if opts.ProfileID == "" {
		return nil, errors.New("bridge: a default agent profile is required")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Bridge{
		store:     opts.Store,
		agents:    opts.Agents,
		sender:    opts.Sender,
		streamer:  opts.Streamer,
		profileID: opts.ProfileID,
		tenantID:  opts.TenantID,
		operators: append([]string(nil), opts.OperatorIDs...),
		onAgent:   opts.OnAgentRegistered,
		log:       logger,
		backoff:   defaultBackoff,
	}, nil
}

// HandleMessage processes one inbound event. Duplicate deliveries and messages the bot
// must ignore are silent no-ops.
func (b *Bridge) HandleMessage(ctx context.Context, msg chat.Message) error {
	if msg.SenderType == "app" {
		return nil
	}
	if !msg.IsDirect() && !msg.MentionsSomeone() {
		return nil
	}
	if msg.Text == "" {
		return nil
	}

	first, err := b.store.MarkEvent(ctx, msg.EventID, "")
	if err != nil {
		return fmt.Errorf("dedupe event: %w", err)
	}
	if !first {
		b.log.Debug("duplicate event ignored", "event_id", msg.EventID)
		return nil
	}

	key := msg.ConversationKey()
	actor := upstream.Actor{TenantID: b.tenantID, UserID: msg.SenderID}

	agentID, bound, err := b.store.AgentFor(ctx, key)
	if err != nil {
		return fmt.Errorf("lookup conversation: %w", err)
	}

	if !bound {
		agent, err := b.agents.Launch(ctx, upstream.LaunchRequest{
			ProfileID:      b.profileID,
			Name:           agentName(key),
			Text:           msg.Text,
			Actor:          actor,
			IdempotencyKey: "launch:" + key + ":" + msg.EventID,
		})
		if err != nil {
			return fmt.Errorf("launch agent: %w", err)
		}
		if err := b.store.Bind(ctx, key, agent.ID, b.profileID); err != nil {
			return fmt.Errorf("bind conversation: %w", err)
		}
		b.log.Info("agent launched", "conversation", key, "agent_id", agent.ID)
		if b.onAgent != nil {
			b.onAgent(agent.ID)
		}
		return nil
	}

	if err := b.agents.SendInput(ctx, agentID, msg.Text, actor, "input:"+msg.EventID); err != nil {
		// A conflict means this event was already accepted: treat it as delivered.
		if !upstream.IsStatus(err, 409) {
			return fmt.Errorf("send input: %w", err)
		}
		b.log.Debug("input already accepted", "event_id", msg.EventID, "agent_id", agentID)
	}
	return nil
}

// Reply sends agent output to the conversation that owns the agent.
func (b *Bridge) Reply(ctx context.Context, agentID, text, uuid string) error {
	if text == "" {
		return nil
	}
	key, ok, err := b.store.ConversationFor(ctx, agentID)
	if err != nil {
		return fmt.Errorf("lookup conversation: %w", err)
	}
	if !ok {
		return fmt.Errorf("no conversation bound to agent %s", agentID)
	}
	chatID, ok := chat.ChatIDFromKey(key)
	if !ok {
		return fmt.Errorf("unparsable conversation key %q", key)
	}
	if _, err := b.sender.SendText(ctx, chatID, text, uuid); err != nil {
		return fmt.Errorf("send reply: %w", err)
	}
	return nil
}

// agentName builds a short, stable name for a launched agent.
func agentName(key string) string {
	if len(key) > 40 {
		key = key[:40]
	}
	return "relay " + key
}
