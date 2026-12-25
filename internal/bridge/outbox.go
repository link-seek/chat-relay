package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/link-seek/chat-relay/internal/chat"
)

const (
	maxOutboxAttempts = 5
	outboxBaseBackoff = 5 * time.Second
	outboxMaxBackoff  = 5 * time.Minute
)

// outboxMessage is the payload stored for a pending chat send. Kind "file" names an
// upstream artifact to download and post as a file message; empty means text.
type outboxMessage struct {
	ChatID     string `json:"chat_id"`
	ReplyTo    string `json:"reply_to,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Text       string `json:"text,omitempty"`
	AgentID    string `json:"agent_id,omitempty"`
	ArtifactID string `json:"artifact_id,omitempty"`
	UUID       string `json:"uuid"`
}

// Reply queues agent output for delivery. Queuing decouples "the model produced text"
// from "the chat platform accepted it", so a crash between the two does not lose it.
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
	replyTo := b.threadReply(ctx, key)
	chunks := chat.SplitText(text, chat.MaxTextBytes)
	if len(chunks) == 0 {
		return nil
	}
	for i, chunk := range chunks {
		payload, err := json.Marshal(outboxMessage{ChatID: chatID, ReplyTo: replyTo, Text: chunk, UUID: textChunkUUID(uuid, i)})
		if err != nil {
			return fmt.Errorf("encode outbox payload: %w", err)
		}
		if _, err := b.store.Enqueue(ctx, key, string(payload)); err != nil {
			return err
		}
	}
	return nil
}

// textChunkUUID keeps the first chunk's idempotency key and derives short, stable keys
// for subsequent chunks so each chunk deduplicates independently.
func textChunkUUID(base string, index int) string {
	if index == 0 {
		return base
	}
	suffix := ":" + strconv.Itoa(index)
	if len(base)+len(suffix) <= 50 {
		return base + suffix
	}
	sum := sha256.Sum256([]byte(base))
	return "p" + fmt.Sprintf("%x", sum[:12]) + suffix
}

// ReplyArtifact queues an agent-produced artifact for delivery as a chat file. The
// artifact is fetched when the outbox sends it, so retries see the same immutable bytes.
func (b *Bridge) ReplyArtifact(ctx context.Context, agentID, artifactID, uuid string) error {
	if artifactID == "" {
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
	claimed, err := b.store.ClaimArtifact(ctx, chatID, artifactID)
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	payload, err := json.Marshal(outboxMessage{
		ChatID:     chatID,
		ReplyTo:    b.threadReply(ctx, key),
		Kind:       "file",
		AgentID:    agentID,
		ArtifactID: artifactID,
		UUID:       uuid,
	})
	if err != nil {
		return fmt.Errorf("encode outbox payload: %w", err)
	}
	if _, err := b.store.Enqueue(ctx, key, string(payload)); err != nil {
		_ = b.store.ReleaseArtifact(ctx, chatID, artifactID)
		return err
	}
	return nil
}

// RunOutbox drains pending sends until the context ends.
func (b *Bridge) RunOutbox(ctx context.Context) error {
	interval := b.outboxInterval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := b.FlushOutbox(ctx); err != nil && ctx.Err() == nil {
			b.log.Warn("outbox flush failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// FlushOutbox sends everything due and reports how many messages went out.
func (b *Bridge) FlushOutbox(ctx context.Context) (int, error) {
	items, err := b.store.DueOutbox(ctx, b.now(), 20)
	if err != nil {
		return 0, err
	}
	sent := 0
	var firstErr error
	for _, item := range items {
		var message outboxMessage
		if err := json.Unmarshal([]byte(item.Payload), &message); err != nil {
			// A malformed row can never succeed; retire it instead of retrying forever.
			if err := b.store.MarkFailed(ctx, item.ID, item.Attempts+1, "undecodable payload"); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		messageID, err := b.deliverOutbox(ctx, message)
		if err != nil {
			attempts := item.Attempts + 1
			if attempts >= maxOutboxAttempts {
				if err := b.store.MarkFailed(ctx, item.ID, attempts, err.Error()); err != nil && firstErr == nil {
					firstErr = err
				}
				if message.Kind == "file" {
					_ = b.store.ReleaseArtifact(ctx, message.ChatID, message.ArtifactID)
				}
				b.log.Error("outbox message dropped", "conversation", item.Conversation, "attempts", attempts, "error", err)
				continue
			}
			delay := outboxBackoff(attempts)
			var chatErr *chat.Error
			if errors.As(err, &chatErr) && chatErr.RetryAfter > 0 {
				// The platform told us exactly how long to wait; clamp it to our ceiling.
				delay = chatErr.RetryAfter
				if delay > outboxMaxBackoff {
					delay = outboxMaxBackoff
				}
			}
			if err := b.store.MarkRetry(ctx, item.ID, attempts, b.now().Add(delay), err.Error()); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		b.recordBotMessage(ctx, item.Conversation, messageID)
		if err := b.store.MarkSent(ctx, item.ID); err != nil && firstErr == nil {
			firstErr = err
		}
		sent++
	}
	return sent, firstErr
}

// deliverOutbox performs one pending send, fetching artifact bytes for file messages.
func (b *Bridge) deliverOutbox(ctx context.Context, message outboxMessage) (string, error) {
	if message.Kind == "file" {
		if message.AgentID == "" || message.ArtifactID == "" {
			return "", errors.New("file outbox message missing agent or artifact id")
		}
		artifact, err := b.agents.DownloadArtifact(ctx, message.AgentID, message.ArtifactID)
		if err != nil {
			return "", fmt.Errorf("download artifact %s: %w", message.ArtifactID, err)
		}
		if len(artifact.Data) == 0 {
			return "", fmt.Errorf("artifact %s has no content", message.ArtifactID)
		}
		return b.sendFile(ctx, message.ChatID, message.ReplyTo, artifact.Filename, artifact.ContentType, artifact.Data, message.UUID)
	}
	return b.sendText(ctx, message.ChatID, message.ReplyTo, message.Text, message.UUID)
}

// outboxBackoff grows exponentially and caps, so a platform outage does not turn into
// a hot retry loop.
func outboxBackoff(attempts int) time.Duration {
	if attempts <= 1 {
		return outboxBaseBackoff
	}
	delay := outboxBaseBackoff
	for i := 1; i < attempts; i++ {
		delay *= 2
		if delay >= outboxMaxBackoff {
			return outboxMaxBackoff
		}
	}
	return delay
}
