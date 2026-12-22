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
	SendInput(ctx context.Context, agentID, text string, actor upstream.Actor, idempotencyKey string, files ...upstream.InputFile) error
	OpenInteractions(ctx context.Context, agentID string) ([]upstream.Interaction, error)
	AllInteractions(ctx context.Context, agentID string) ([]upstream.Interaction, error)
	Resolve(ctx context.Context, agentID, interactionID string, answers []upstream.Answer, actor upstream.Actor) (upstream.Interaction, error)
	DownloadArtifact(ctx context.Context, agentID, artifactID string) (upstream.ArtifactFile, error)
	ReadyToolCalls(ctx context.Context) ([]upstream.ToolCall, error)
	SubmitToolCallResult(ctx context.Context, agentID, toolCallID string, result upstream.ToolResult) error
}

// Sender posts messages back to the chat platform.
type Sender interface {
	SendText(ctx context.Context, chatID, text, uuid string) (string, error)
	SendCard(ctx context.Context, chatID, cardJSON, uuid string) (string, error)
	SendFile(ctx context.Context, chatID, filename, contentType string, data []byte, uuid string) (string, error)
	UpdateCard(ctx context.Context, messageID, cardJSON string) error
}

// ThreadReader resolves the thread id of a message used for scheduled threads.
type ThreadReader interface {
	MessageThread(ctx context.Context, messageID string) (string, error)
}

// FileDownloader fetches inbound message attachments from the chat platform.
type FileDownloader interface {
	DownloadMessageResource(ctx context.Context, messageID, fileKey, kind string) (chat.Resource, error)
}

// ProfileOption is a named profile offered on the selection card.
type ProfileOption struct {
	Name string
	ID   string
}

// profileChoiceTTL is how long a profile selection card stays answerable.
const profileChoiceTTL = time.Hour

// ErrSelectionExpired is returned when a profile selection card is clicked after expiry.
var ErrSelectionExpired = errors.New("bridge: profile selection expired")

// Options wires the bridge.
type Options struct {
	Store     *store.Store
	Agents    AgentClient
	Sender    Sender
	Files     FileDownloader
	Threads   ThreadReader
	Streamer  Streamer
	ProfileID string
	// Profiles enables the selection card when it has more than one entry. ProfileID
	// stays the default for single-profile deployments.
	Profiles []ProfileOption
	// TenantID is recorded as the actor's provider tenant on every inbound message.
	TenantID string
	// OperatorIDs is the allowlist of users allowed to answer interaction cards.
	OperatorIDs []string
	// OnAgentRegistered is called with each newly bound agent id, so the caller can
	// start a stream worker for it.
	OnAgentRegistered func(agentID string)
	Logger            *slog.Logger
}

// Bridge routes inbound chat messages to agents.
type Bridge struct {
	store          *store.Store
	agents         AgentClient
	sender         Sender
	files          FileDownloader
	threads        ThreadReader
	streamer       Streamer
	profileID      string
	profiles       []ProfileOption
	tenantID       string
	operators      []string
	onAgent        func(string)
	outboxInterval time.Duration
	now            func() time.Time
	log            *slog.Logger
	backoff        time.Duration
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
		store:          opts.Store,
		agents:         opts.Agents,
		sender:         opts.Sender,
		files:          opts.Files,
		threads:        opts.Threads,
		streamer:       opts.Streamer,
		profileID:      opts.ProfileID,
		profiles:       append([]ProfileOption(nil), opts.Profiles...),
		tenantID:       opts.TenantID,
		operators:      append([]string(nil), opts.OperatorIDs...),
		onAgent:        opts.OnAgentRegistered,
		log:            logger,
		outboxInterval: time.Second,
		now:            time.Now,
		backoff:        defaultBackoff,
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
	if !msg.HasContent() {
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
		if len(b.profiles) > 1 {
			encodedAttachments, err := encodeAttachments(msg.Attachments)
			if err != nil {
				return fmt.Errorf("save pending launch attachments: %w", err)
			}
			pending := store.PendingLaunch{
				Conversation: key,
				ChatID:       msg.ChatID,
				Text:         msg.Text,
				ActorTenant:  b.tenantID,
				ActorUser:    msg.SenderID,
				EventID:      msg.EventID,
				MessageID:    msg.MessageID,
				Attachments:  encodedAttachments,
				ExpiresAt:    b.now().Add(profileChoiceTTL).Unix(),
			}
			if err := b.store.SavePendingLaunch(ctx, pending); err != nil {
				return fmt.Errorf("save pending launch: %w", err)
			}
			choices := make([]chat.ProfileChoice, 0, len(b.profiles))
			for _, profile := range b.profiles {
				choices = append(choices, chat.ProfileChoice{Name: profile.Name, ID: profile.ID})
			}
			cardJSON, err := chat.BuildProfileCard(key, choices)
			if err != nil {
				return fmt.Errorf("build profile card: %w", err)
			}
			if _, err := b.sender.SendCard(ctx, msg.ChatID, cardJSON, "profile:"+key+":"+msg.EventID); err != nil {
				return fmt.Errorf("send profile card: %w", err)
			}
			b.log.Info("profile selection card sent", "conversation", key)
			return nil
		}
		files, err := b.loadAttachments(ctx, msg.MessageID, msg.Attachments)
		if err != nil {
			return err
		}
		agent, err := b.agents.Launch(ctx, upstream.LaunchRequest{
			ProfileID:      b.profileID,
			Name:           agentName(key),
			Text:           msg.Text,
			Files:          files,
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

	files, err := b.loadAttachments(ctx, msg.MessageID, msg.Attachments)
	if err != nil {
		return err
	}
	if err := b.agents.SendInput(ctx, agentID, msg.Text, actor, "input:"+msg.EventID, files...); err != nil {
		// A conflict means this event was already accepted: treat it as delivered.
		if !upstream.IsStatus(err, 409) {
			return fmt.Errorf("send input: %w", err)
		}
		b.log.Debug("input already accepted", "event_id", msg.EventID, "agent_id", agentID)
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
