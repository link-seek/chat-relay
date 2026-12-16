// Package chat adapts the chat platform transport to relay-internal events.
//
// The long connection is outbound only: this package dials the platform, decodes events
// and hands them to the bridge. Nothing here listens on a socket.
package chat

import (
	"context"
	"fmt"
	"log/slog"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/larksuite/oapi-sdk-go/v3/ws"
)

// Handlers are the bridge callbacks invoked with SDK-decoded platform events.
type Handlers struct {
	// OnMessage receives every message event the bot is allowed to see.
	OnMessage func(ctx context.Context, event *larkim.P2MessageReceiveV1) error
	// OnCard receives interactive card callbacks (button clicks).
	OnCard func(ctx context.Context, event *larkcallback.CardActionTriggerEvent) (*larkcallback.CardActionTriggerResponse, error)
}

// Connector owns the outbound long connection and its reconnection behavior.
type Connector struct {
	client *ws.Client
	logger *slog.Logger
}

// NewConnector builds the long-connection client. It does not connect until Start.
func NewConnector(appID, appSecret string, handlers Handlers, logger *slog.Logger) *Connector {
	eventDispatcher := dispatcher.NewEventDispatcher("", "")
	if handlers.OnMessage != nil {
		eventDispatcher.OnP2MessageReceiveV1(handlers.OnMessage)
	}
	if handlers.OnCard != nil {
		eventDispatcher.OnP2CardActionTrigger(handlers.OnCard)
	}

	client := ws.NewClient(appID, appSecret,
		ws.WithEventHandler(eventDispatcher),
		ws.WithAutoReconnect(true),
		ws.WithLogLevel(larkcore.LogLevelInfo),
	)
	return &Connector{client: client, logger: logger}
}

// Start blocks until the caller cancels ctx or the connection ends permanently.
// Transient drops are handled inside the SDK.
func (c *Connector) Start(ctx context.Context) error {
	if err := c.client.Start(ctx); err != nil {
		return fmt.Errorf("long connection: %w", err)
	}
	return nil
}

// Stop closes the connection and waits for its goroutines to finish.
func (c *Connector) Stop(ctx context.Context) error {
	if err := c.client.CloseAndWait(ctx); err != nil {
		return fmt.Errorf("close long connection: %w", err)
	}
	return nil
}
