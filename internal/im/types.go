package im

import "strings"

// Message is the provider-neutral inbound event delivered by a Provider.
type Message struct {
	Provider    string
	EventID     string
	ChatID      string
	ChatType    string // p2p | group
	MessageID   string
	ThreadID    string
	RootID      string
	ParentID    string
	SenderID    string
	SenderType  string // user | app
	Text        string
	Mentions    []Mention
	Attachments []Attachment
}

// Mention is one user or bot reference in an inbound message.
type Mention struct {
	Key    string
	Name   string
	UserID string
}

// Attachment is a file or image reference on an inbound message.
type Attachment struct {
	Kind     string // file | image
	Key      string
	FileName string
}

// Resource is downloaded attachment content.
type Resource struct {
	Filename    string
	ContentType string
	Data        []byte
}

// HasContent reports whether the message carries text or an attachment.
func (m Message) HasContent() bool { return strings.TrimSpace(m.Text) != "" || len(m.Attachments) > 0 }

// IsDirect reports a one-to-one conversation.
func (m Message) IsDirect() bool { return m.ChatType == "p2p" }

// MentionsSomeone reports whether the message references at least one user or bot.
func (m Message) MentionsSomeone() bool { return len(m.Mentions) > 0 }

// ConversationKey returns the canonical provider-prefixed routing key.
func (m Message) ConversationKey() string {
	provider := m.Provider
	if provider == "" {
		provider = DefaultProvider
	}
	key := Key{Provider: provider, ChatID: m.ChatID, ThreadID: m.ThreadID, Direct: m.IsDirect()}
	return key.String()
}
