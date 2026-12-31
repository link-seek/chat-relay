// Package im defines the provider-neutral messaging contract used by the bridge.
//
// A provider owns its transport (long connection, webhook, SDK), payload parsing,
// cards, files and thread semantics. The bridge only sees Message/Target and the
// capability flags below.
package im

import "strings"

// DefaultProvider is used for legacy conversation keys created before provider
// prefixes existed. All new keys should carry an explicit provider.
const DefaultProvider = "feishu"

// Key identifies one agent conversation. The format is:
//
//	<provider>:dm:<chat-id>
//	<provider>:chat:<chat-id>
//	<provider>:chat:<chat-id>:thread:<thread-id>
//
// Legacy "chat:<id>" and "dm:<id>" keys are read as DefaultProvider.
type Key struct {
	Provider string
	ChatID   string
	ThreadID string
	Direct   bool
}

// String renders the canonical key.
func (k Key) String() string {
	provider := k.Provider
	if provider == "" {
		provider = DefaultProvider
	}
	if k.Direct {
		return provider + ":dm:" + k.ChatID
	}
	if k.ThreadID != "" {
		return provider + ":chat:" + k.ChatID + ":thread:" + k.ThreadID
	}
	return provider + ":chat:" + k.ChatID
}

// ParseKey accepts both canonical provider-prefixed keys and the legacy
// Feishu-only keys. It returns ok=false for malformed values.
func ParseKey(value string) (Key, bool) {
	if value == "" {
		return Key{}, false
	}
	provider := DefaultProvider
	rest := value
	if idx := strings.Index(value, ":"); idx > 0 {
		head := value[:idx]
		if head == "chat" || head == "dm" {
			// legacy key, provider stays default
		} else if head != "" {
			provider = head
			rest = value[idx+1:]
		}
	}
	switch {
	case strings.HasPrefix(rest, "dm:"):
		chatID := strings.TrimPrefix(rest, "dm:")
		if chatID == "" {
			return Key{}, false
		}
		return Key{Provider: provider, ChatID: chatID, Direct: true}, true
	case strings.HasPrefix(rest, "chat:"):
		body := strings.TrimPrefix(rest, "chat:")
		if body == "" {
			return Key{}, false
		}
		if idx := strings.Index(body, ":thread:"); idx > 0 {
			chatID := body[:idx]
			threadID := body[idx+len(":thread:"):]
			if chatID == "" || threadID == "" {
				return Key{}, false
			}
			return Key{Provider: provider, ChatID: chatID, ThreadID: threadID}, true
		}
		return Key{Provider: provider, ChatID: body}, true
	default:
		return Key{}, false
	}
}

// ProviderFromKey returns the provider namespace, defaulting legacy keys to Feishu.
func ProviderFromKey(value string) (string, bool) {
	key, ok := ParseKey(value)
	if !ok {
		return "", false
	}
	return key.Provider, true
}

// ChatIDFromKey returns the chat id from a canonical or legacy key.
func ChatIDFromKey(value string) (string, bool) {
	key, ok := ParseKey(value)
	if !ok {
		return "", false
	}
	return key.ChatID, true
}

// ThreadIDFromKey returns the thread id when the key is a topic conversation.
func ThreadIDFromKey(value string) (string, bool) {
	key, ok := ParseKey(value)
	if !ok || key.ThreadID == "" {
		return "", false
	}
	return key.ThreadID, true
}
