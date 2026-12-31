package im

import (
	"context"
	"time"
)

// Target identifies where a message is sent. ReplyTo is the provider message id
// used for an in-thread reply, when the provider supports it.
type Target struct {
	ChatID   string
	ThreadID string
	ReplyTo  string
	InThread bool
}

// File is outbound file content.
type File struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Sender sends provider messages. Implementations may split long text internally.
type Sender interface {
	SendText(ctx context.Context, target Target, text, uuid string) (string, error)
	SendCard(ctx context.Context, target Target, card Card, uuid string) (string, error)
	SendFile(ctx context.Context, target Target, file File, uuid string) (string, error)
	UpdateCard(ctx context.Context, messageID string, card Card) error
}

// FileDownloader fetches inbound attachments.
type FileDownloader interface {
	DownloadMessageResource(ctx context.Context, messageID, fileKey, kind string) (Resource, error)
}

// CardBuilder renders the neutral card model for one provider.
type CardBuilder interface {
	Approval(form Form, meta CardMeta) (Card, error)
	Status(title, status string, context []FormPair, template string) (Card, error)
	Profile(conversation string, choices []ProfileChoice) (Card, error)
}

// EventHandler receives provider events. A provider owns transport acknowledgement
// (for example WeCom's five-second callback) before calling the handler.
type EventHandler interface {
	HandleMessage(ctx context.Context, message Message) error
	HandleAction(ctx context.Context, action Action) (ActionResult, error)
}

// Action is a provider-neutral card/button interaction.
type Action struct {
	Provider      string
	Conversation  string
	MessageID     string
	OperatorID    string
	InteractionID string
	ActionValue   string
	ActionName    string
	Payload       map[string]any
}

// ActionResult tells the provider what to render after an action.
type ActionResult struct {
	Toast   string
	Card    Card
	Refresh bool
}

// Provider is one IM integration. A deployment may run one provider at a time;
// multi-provider routing is intentionally outside this contract.
type Provider interface {
	Name() string
	Start(ctx context.Context, handler EventHandler) error
	Sender() Sender
	Files() FileDownloader
	Cards() CardBuilder
	Capabilities() Capabilities
}

// Error is the provider-neutral API error used by retry policies.
type Error struct {
	Status     int
	Code       int
	Message    string
	RetryAfter time.Duration
}

func (e *Error) Error() string { return e.Message }
