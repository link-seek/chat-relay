package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/link-seek/chat-relay/internal/upstream"
)

const (
	defaultBackoff = time.Second
	maxBackoff     = 60 * time.Second
)

// Streamer opens an agent's event stream.
type Streamer interface {
	OpenStream(ctx context.Context, agentID string, lastSequence int64) (upstream.FrameReader, error)
}

// RunStream follows one agent's timeline until the context ends, reconnecting with
// exponential backoff. Saved cursors make a reconnect resume exactly after the last
// delivered event.
func (b *Bridge) RunStream(ctx context.Context, agentID string) error {
	if b.streamer == nil {
		return errors.New("bridge: streamer not configured")
	}
	backoff := b.backoff
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		last, err := b.store.Cursor(ctx, agentID)
		if err != nil {
			return fmt.Errorf("read cursor: %w", err)
		}
		reader, err := b.streamer.OpenStream(ctx, agentID, last)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			b.log.Warn("stream open failed",
				"agent_id", agentID, "last_sequence", last,
				"error", err, "retry_in", backoff.String())
			if !sleepCtx(ctx, backoff) {
				return ctx.Err()
			}
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = b.backoff
		b.log.Info("stream open", "agent_id", agentID, "after_sequence", last)
		b.consumeStream(ctx, agentID, reader)
		if err := reader.Close(); err != nil {
			b.log.Debug("stream close", "agent_id", agentID, "error", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A server-side close is not a failure, but reconnecting instantly would
		// hot-loop if the peer keeps closing immediately.
		b.log.Info("stream ended, reconnecting", "agent_id", agentID, "retry_in", backoff.String())
		if !sleepCtx(ctx, backoff) {
			return ctx.Err()
		}
		backoff = nextBackoff(backoff)
	}
}

// consumeStream reads frames until the stream ends or the context is canceled.
func (b *Bridge) consumeStream(ctx context.Context, agentID string, reader upstream.FrameReader) {
	for {
		frame, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			if ctx.Err() == nil {
				b.log.Warn("stream read error", "agent_id", agentID, "error", err)
			}
			return
		}

		switch frame.Event {
		case "model_output", "tool_result":
			var event upstream.Event
			if err := json.Unmarshal([]byte(frame.Data), &event); err != nil {
				b.log.Warn("undecodable event", "agent_id", agentID, "event", frame.Event, "error", err)
				continue
			}
			sequence := event.Sequence
			if frame.ID != "" {
				if parsed, err := strconv.ParseInt(frame.ID, 10, 64); err == nil {
					sequence = parsed
				}
			}
			if frame.Event == "model_output" {
				if text := event.Text(); text != "" {
					uuid := "out:" + agentID + ":" + strconv.FormatInt(sequence, 10)
					if err := b.Reply(ctx, agentID, text, uuid); err != nil {
						b.log.Error("reply failed", "agent_id", agentID, "error", err)
					}
				}
				// Tool results are explicit actions: storage_upload/tool artifacts are
				// delivered only through feishu_post_file, never auto-posted here.
				for _, artifactID := range event.ArtifactIDs() {
					uuid := "art:" + artifactID + ":" + strconv.FormatInt(sequence, 10)
					if err := b.ReplyArtifact(ctx, agentID, artifactID, uuid); err != nil {
						b.log.Error("artifact reply failed", "agent_id", agentID, "artifact_id", artifactID, "error", err)
					}
				}
			}
			if sequence > 0 {
				// Persist the cursor even when shutdown cancels the stream: the
				// reply is already queued, so a restart must resume after it.
				if err := b.store.SetCursor(context.WithoutCancel(ctx), agentID, sequence); err != nil {
					b.log.Error("cursor update failed", "agent_id", agentID, "error", err)
				}
			}
		case "tool_call_update":
			// Interactions are reconciled from the durable list (M4); a hint is not
			// trusted on its own.
			b.log.Debug("tool call hint", "agent_id", agentID, "data_len", len(frame.Data))
		default:
			// agent_input, tool_result, context_checkpoint, deltas: not chat payloads.
		}
	}
}

func nextBackoff(current time.Duration) time.Duration {
	next := current * 2
	if next > maxBackoff {
		return maxBackoff
	}
	if next <= 0 {
		return defaultBackoff
	}
	return next
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
