package chat

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Message is a decoded inbound chat message, reduced to what routing needs.
type Message struct {
	EventID     string
	ChatID      string
	ChatType    string // p2p | group
	MessageID   string
	ThreadID    string // thread root: the message that started the thread
	RootID      string // topic root / reply tree root
	ParentID    string // message this message replied to
	SenderID    string
	SenderType  string // "user" or "app"
	Text        string
	Mentions    []Mention
	Attachments []Attachment
}

// Attachment is a file or image carried by an inbound message. Key is the platform's
// file_key or image_key; the bytes are downloaded with the message id.
type Attachment struct {
	Kind string // "file" or "image"
	Key  string
	Name string
}

// HasContent reports whether the message carries text or an attachment worth routing.
func (m Message) HasContent() bool { return m.Text != "" || len(m.Attachments) > 0 }

// Mention is a user or bot referenced in the message.
type Mention struct {
	Key    string
	Name   string
	UserID string
}

// IsDirect reports a one-to-one conversation.
func (m Message) IsDirect() bool { return m.ChatType == "p2p" }

// MentionsSomeone reports whether the message references at least one user or bot.
func (m Message) MentionsSomeone() bool { return len(m.Mentions) > 0 }

// ConversationKey is the routing key: one agent per thread when the chat has threads,
// otherwise one agent per group. A plain group message must NOT mint a new key per
// message id, or every mention would launch another agent.
func (m Message) ConversationKey() string {
	if m.IsDirect() {
		return "dm:" + m.ChatID
	}
	if root := m.ThreadID; root != "" {
		return "chat:" + m.ChatID + ":thread:" + root
	}
	return "chat:" + m.ChatID
}

// ThreadIDFromKey returns the thread id when the key is a topic conversation.
func ThreadIDFromKey(key string) (string, bool) {
	const marker = ":thread:"
	idx := strings.Index(key, marker)
	if idx <= 0 {
		return "", false
	}
	thread := key[idx+len(marker):]
	if thread == "" {
		return "", false
	}
	return thread, true
}

// ChatIDFromKey recovers the chat id from a conversation key.
func ChatIDFromKey(key string) (string, bool) {
	if strings.HasPrefix(key, "dm:") {
		return strings.TrimPrefix(key, "dm:"), true
	}
	if strings.HasPrefix(key, "chat:") {
		rest := strings.TrimPrefix(key, "chat:")
		if idx := strings.Index(rest, ":thread:"); idx > 0 {
			return rest[:idx], true
		}
		if rest != "" {
			return rest, true // plain group key: chat:<chat id>
		}
	}
	return "", false
}

// rawEvent mirrors the fields of the platform's message event the relay needs.
// Decoding our own structs keeps the adapter testable from recorded payloads and
// independent of the SDK's generated type names.
type rawEvent struct {
	Schema string `json:"schema"`
	Header struct {
		EventID   string `json:"event_id"`
		EventType string `json:"event_type"`
	} `json:"header"`
	Event struct {
		Sender struct {
			SenderID struct {
				OpenID string `json:"open_id"`
			} `json:"sender_id"`
			SenderType string `json:"sender_type"`
			TenantKey  string `json:"tenant_key"`
		} `json:"sender"`
		Message struct {
			MessageID   string `json:"message_id"`
			ChatID      string `json:"chat_id"`
			ChatType    string `json:"chat_type"`
			MessageType string `json:"message_type"`
			Content     string `json:"content"`
			RootID      string `json:"root_id"`
			ThreadID    string `json:"thread_id"`
			ParentID    string `json:"parent_id"`
			Mentions    []struct {
				Key  string `json:"key"`
				Name string `json:"name"`
				ID   struct {
					OpenID string `json:"open_id"`
				} `json:"id"`
			} `json:"mentions"`
		} `json:"message"`
	} `json:"event"`
}

// ParseMessageEvent decodes a raw message event payload.
func ParseMessageEvent(payload []byte) (Message, error) {
	var raw rawEvent
	if err := json.Unmarshal(payload, &raw); err != nil {
		return Message{}, fmt.Errorf("decode message event: %w", err)
	}
	msg := raw.Event.Message
	if msg.MessageID == "" || msg.ChatID == "" {
		return Message{}, fmt.Errorf("decode message event: missing message_id or chat_id")
	}
	var text string
	var attachments []Attachment
	switch msg.MessageType {
	case "text":
		var content struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(msg.Content), &content); err != nil {
			return Message{}, fmt.Errorf("decode message content: %w", err)
		}
		text = content.Text
	case "file":
		var content struct {
			FileKey  string `json:"file_key"`
			FileName string `json:"file_name"`
		}
		if err := json.Unmarshal([]byte(msg.Content), &content); err != nil {
			return Message{}, fmt.Errorf("decode file content: %w", err)
		}
		if content.FileKey == "" {
			return Message{}, fmt.Errorf("file message missing file_key")
		}
		attachments = append(attachments, Attachment{Kind: "file", Key: content.FileKey, Name: content.FileName})
	case "image":
		var content struct {
			ImageKey string `json:"image_key"`
		}
		if err := json.Unmarshal([]byte(msg.Content), &content); err != nil {
			return Message{}, fmt.Errorf("decode image content: %w", err)
		}
		if content.ImageKey == "" {
			return Message{}, fmt.Errorf("image message missing image_key")
		}
		attachments = append(attachments, Attachment{Kind: "image", Key: content.ImageKey})
	default:
		return Message{}, fmt.Errorf("unsupported message type %q", msg.MessageType)
	}

	mentions := make([]Mention, 0, len(msg.Mentions))
	for _, mention := range msg.Mentions {
		mentions = append(mentions, Mention{Key: mention.Key, Name: mention.Name, UserID: mention.ID.OpenID})
	}

	thread := msg.ThreadID
	if thread == "" {
		thread = msg.RootID
	}
	if thread == "" && msg.ParentID != "" {
		thread = msg.ParentID
	}

	return Message{
		EventID:     raw.Header.EventID,
		ChatID:      msg.ChatID,
		ChatType:    msg.ChatType,
		MessageID:   msg.MessageID,
		ThreadID:    thread,
		RootID:      msg.RootID,
		ParentID:    msg.ParentID,
		SenderID:    raw.Event.Sender.SenderID.OpenID,
		SenderType:  raw.Event.Sender.SenderType,
		Text:        stripMentionKeys(text, mentions),
		Mentions:    mentions,
		Attachments: attachments,
	}, nil
}

// stripMentionKeys removes the "@_user_N" placeholders from the visible text.
func stripMentionKeys(text string, mentions []Mention) string {
	for _, mention := range mentions {
		if mention.Key == "" {
			continue
		}
		text = strings.ReplaceAll(text, mention.Key, "")
	}
	return strings.TrimSpace(text)
}
