package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/upstream"
)

const toolWorkerInterval = 10 * time.Second

// RunToolWorker polls project-wide ready custom tool calls and executes the Feishu
// tools in this process. It keeps working after individual failures.
func (b *Bridge) RunToolWorker(ctx context.Context) error {
	interval := toolWorkerInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := b.ProcessToolCalls(ctx); err != nil && ctx.Err() == nil {
			b.log.Warn("tool worker poll failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// ProcessToolCalls executes one batch of ready custom tool calls.
func (b *Bridge) ProcessToolCalls(ctx context.Context) (int, error) {
	calls, err := b.agents.ReadyToolCalls(ctx)
	if err != nil {
		return 0, fmt.Errorf("list ready tool calls: %w", err)
	}
	processed := 0
	for _, call := range calls {
		if err := b.processToolCall(ctx, call); err != nil {
			b.log.Error("tool call failed", "tool_call_id", call.ID, "name", call.Name, "error", err)
			continue
		}
		processed++
	}
	return processed, nil
}

func (b *Bridge) processToolCall(ctx context.Context, call upstream.ToolCall) error {
	result := upstream.ToolResult{Outcome: "failed"}
	switch call.Name {
	case "feishu_post_message":
		text, _ := call.Input["text"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: "feishu_post_message: text is required"}}
			break
		}
		chatID, err := b.conversationChatID(ctx, call.AgentID)
		if err != nil {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: err.Error()}}
			break
		}
		replyTo, err := b.conversationAnchor(ctx, call.AgentID)
		if err != nil {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: err.Error()}}
			break
		}
		messageID, err := b.sendText(ctx, chatID, replyTo, text, "tool:"+call.ID)
		if err != nil {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: err.Error()}}
			break
		}
		result.Outcome = "succeeded"
		b.recordBotForAgent(ctx, call.AgentID, messageID)
		result.ContentBlocks = []upstream.Block{{Type: "text", Text: "sent message " + messageID}}
	case "feishu_post_file":
		artifactID := stringInput(call.Input, "artifact_id")
		if artifactID == "" {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: "feishu_post_file: artifact_id is required"}}
			break
		}
		chatID, err := b.conversationChatID(ctx, call.AgentID)
		if err != nil {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: err.Error()}}
			break
		}
		claimed, err := b.store.ClaimArtifact(ctx, chatID, artifactID)
		if err != nil {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: err.Error()}}
			break
		}
		if !claimed {
			result.Outcome = "succeeded"
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: "artifact already delivered"}}
			break
		}
		artifact, err := b.agents.DownloadArtifact(ctx, call.AgentID, artifactID)
		if err != nil {
			_ = b.store.ReleaseArtifact(ctx, chatID, artifactID)
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: err.Error()}}
			break
		}
		replyTo, err := b.conversationAnchor(ctx, call.AgentID)
		if err != nil {
			_ = b.store.ReleaseArtifact(ctx, chatID, artifactID)
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: err.Error()}}
			break
		}
		messageID, err := b.sendFile(ctx, chatID, replyTo, artifact.Filename, artifact.ContentType, artifact.Data, "tool:"+call.ID)
		if err != nil {
			_ = b.store.ReleaseArtifact(ctx, chatID, artifactID)
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: err.Error()}}
			break
		}
		result.Outcome = "succeeded"
		b.recordBotForAgent(ctx, call.AgentID, messageID)
		result.ContentBlocks = []upstream.Block{{Type: "text", Text: "sent file " + messageID}}
	case "feishu_fetch_file":
		messageID := stringInput(call.Input, "message_id")
		fileKey := stringInput(call.Input, "file_key")
		kind := stringInput(call.Input, "kind")
		if messageID == "" || fileKey == "" {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: "feishu_fetch_file: message_id and file_key are required"}}
			break
		}
		if b.files == nil {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: "feishu_fetch_file: file downloader is not configured"}}
			break
		}
		resource, err := b.files.DownloadMessageResource(ctx, messageID, fileKey, kind)
		if err != nil {
			result.ContentBlocks = []upstream.Block{{Type: "text", Text: err.Error()}}
			break
		}
		result.Outcome = "succeeded"
		result.ContentBlocks = []upstream.Block{
			{Type: "text", Text: "fetched " + resource.Filename},
			{Type: "media", Filename: resource.Filename, MediaType: resource.ContentType, Data: base64.StdEncoding.EncodeToString(resource.Data)},
		}
	default:
		result.ContentBlocks = []upstream.Block{{Type: "text", Text: "unknown tool " + call.Name}}
		b.log.Warn("unknown custom tool call", "tool_call_id", call.ID, "name", call.Name)
	}
	if err := b.agents.SubmitToolCallResult(ctx, call.AgentID, call.ID, result); err != nil {
		return fmt.Errorf("submit tool result: %w", err)
	}
	return nil
}

func (b *Bridge) conversationChatID(ctx context.Context, agentID string) (string, error) {
	key, ok, err := b.store.ConversationFor(ctx, agentID)
	if err != nil {
		return "", fmt.Errorf("lookup conversation: %w", err)
	}
	if !ok {
		return "", errors.New("no conversation bound to agent " + agentID)
	}
	chatID, ok := chat.ChatIDFromKey(key)
	if !ok {
		return "", fmt.Errorf("unparsable conversation key %q", key)
	}
	return chatID, nil
}

func (b *Bridge) recordBotForAgent(ctx context.Context, agentID, messageID string) {
	key, ok, err := b.store.ConversationFor(ctx, agentID)
	if err != nil || !ok {
		return
	}
	b.recordBotMessage(ctx, key, messageID)
}

func (b *Bridge) conversationAnchor(ctx context.Context, agentID string) (string, error) {
	key, ok, err := b.store.ConversationFor(ctx, agentID)
	if err != nil {
		return "", fmt.Errorf("lookup conversation: %w", err)
	}
	if !ok {
		return "", errors.New("no conversation bound to agent " + agentID)
	}
	return b.threadReply(ctx, key), nil
}

func stringInput(input map[string]any, key string) string {
	if input == nil {
		return ""
	}
	value, _ := input[key].(string)
	return strings.TrimSpace(value)
}
