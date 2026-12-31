package im

import "testing"

func TestParseLegacyFeishuKeys(t *testing.T) {
	key, ok := ParseKey("chat:oc-1:thread:omt-A")
	if !ok || key.Provider != "feishu" || key.ChatID != "oc-1" || key.ThreadID != "omt-A" || key.Direct {
		t.Fatalf("legacy thread key = %#v, %v", key, ok)
	}
	key, ok = ParseKey("dm:oc-dm")
	if !ok || key.Provider != "feishu" || key.ChatID != "oc-dm" || !key.Direct {
		t.Fatalf("legacy dm key = %#v, %v", key, ok)
	}
}

func TestParseCanonicalProviderKeys(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Key
	}{
		{"feishu:chat:oc-1", Key{Provider: "feishu", ChatID: "oc-1"}},
		{"feishu:chat:oc-1:thread:omt-A", Key{Provider: "feishu", ChatID: "oc-1", ThreadID: "omt-A"}},
		{"feishu:dm:oc-1", Key{Provider: "feishu", ChatID: "oc-1", Direct: true}},
		{"wecom:chat:chat-1", Key{Provider: "wecom", ChatID: "chat-1"}},
		{"wecom:dm:user-1", Key{Provider: "wecom", ChatID: "user-1", Direct: true}},
	} {
		got, ok := ParseKey(tc.in)
		if !ok || got != tc.want {
			t.Fatalf("ParseKey(%q) = %#v, %v; want %#v", tc.in, got, ok, tc.want)
		}
	}
}

func TestCanonicalKeyRoundTrip(t *testing.T) {
	key := Key{Provider: "feishu", ChatID: "oc-1", ThreadID: "omt-A"}
	if got := key.String(); got != "feishu:chat:oc-1:thread:omt-A" {
		t.Fatalf("key = %q", got)
	}
	parsed, ok := ParseKey(key.String())
	if !ok || parsed != key {
		t.Fatalf("round trip = %#v, %v; want %#v", parsed, ok, key)
	}
}

func TestMessageConversationKeyUsesProvider(t *testing.T) {
	msg := Message{Provider: "wecom", ChatID: "chat-1", ThreadID: "ignored"}
	if got := msg.ConversationKey(); got != "wecom:chat:chat-1" {
		t.Fatalf("key = %q", got)
	}
}
