package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseMessageEventGroupMention(t *testing.T) {
	payload := []byte(`{
		"schema":"2.0",
		"header":{"event_id":"evt-1","event_type":"im.message.receive_v1"},
		"event":{
			"sender":{"sender_id":{"open_id":"ou_owner"},"sender_type":"user","tenant_key":"t1"},
			"message":{
				"message_id":"om-1","chat_id":"oc-1","chat_type":"group","message_type":"text",
				"content":"{\"text\":\"@_user_1 run the tests\"}",
				"mentions":[{"key":"@_user_1","name":"relay","id":{"open_id":"ou_bot"}}]
			}
		}
	}`)
	msg, err := ParseMessageEvent(payload)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if msg.EventID != "evt-1" || msg.ChatID != "oc-1" || msg.SenderID != "ou_owner" {
		t.Fatalf("fields = %#v", msg)
	}
	if msg.Text != "run the tests" {
		t.Fatalf("text = %q", msg.Text)
	}
	if !msg.MentionsSomeone() || msg.Mentions[0].Name != "relay" {
		t.Fatalf("mentions = %#v", msg.Mentions)
	}
	if msg.ConversationKey() != "chat:oc-1" {
		t.Fatalf("key = %q", msg.ConversationKey())
	}
}

func TestParseMessageEventThreadReply(t *testing.T) {
	payload := []byte(`{
		"header":{"event_id":"evt-2"},
		"event":{"sender":{"sender_id":{"open_id":"ou_owner"},"sender_type":"user"},
			"message":{"message_id":"om-2","chat_id":"oc-1","chat_type":"group","message_type":"text",
				"content":"{\"text\":\"more\"}","root_id":"om-root",
				"mentions":[{"key":"@_user_1","name":"relay","id":{"open_id":"ou_bot"}}]}}
	}`)
	msg, err := ParseMessageEvent(payload)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if msg.ConversationKey() != "chat:oc-1:thread:om-root" {
		t.Fatalf("key = %q", msg.ConversationKey())
	}
}

func TestConversationKeyDirectAndChatIDFromKey(t *testing.T) {
	if got := (Message{ChatID: "oc-dm", ChatType: "p2p", MessageID: "om"}).ConversationKey(); got != "dm:oc-dm" {
		t.Fatalf("dm key = %q", got)
	}
	chatID, ok := ChatIDFromKey("chat:oc-g:thread:om-root")
	if !ok || chatID != "oc-g" {
		t.Fatalf("chat id = %q,%v", chatID, ok)
	}
	chatID, ok = ChatIDFromKey("dm:oc-dm")
	if !ok || chatID != "oc-dm" {
		t.Fatalf("dm chat id = %q,%v", chatID, ok)
	}
	if _, ok := ChatIDFromKey("nonsense"); ok {
		t.Fatal("unparsable key accepted")
	}
}

func TestParseMessageEventRejectsUnsupportedType(t *testing.T) {
	payload := []byte(`{"header":{"event_id":"e"},"event":{"message":{"message_id":"m","chat_id":"c","chat_type":"group","message_type":"audio","content":"{}"}}}`)
	if _, err := ParseMessageEvent(payload); err == nil {
		t.Fatal("expected error for unsupported message type")
	}
}

func TestSendTextCachesTenantToken(t *testing.T) {
	var tokenCalls, sendCalls atomic.Int32
	var gotAuth, gotText, gotUUID, gotChat string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			tokenCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"t-123","expire":7200}`))
		case "/open-apis/im/v1/messages":
			sendCalls.Add(1)
			gotAuth = r.Header.Get("Authorization")
			gotChat = r.URL.Query().Get("receive_id_type")
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotUUID = body["uuid"]
			var content map[string]string
			_ = json.Unmarshal([]byte(body["content"]), &content)
			gotText = content["text"]
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"message_id":"om-out-1"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "secret"})
	if err != nil {
		t.Fatalf("new api: %v", err)
	}
	for i := 0; i < 2; i++ {
		id, err := api.SendText(context.Background(), "oc-1", "hello", "uuid-1")
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		if id != "om-out-1" {
			t.Fatalf("message id = %q", id)
		}
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("token fetched %d times, want 1 (cached)", tokenCalls.Load())
	}
	if sendCalls.Load() != 2 {
		t.Fatalf("send calls = %d", sendCalls.Load())
	}
	if gotAuth != "Bearer t-123" {
		t.Fatalf("authorization = %q", gotAuth)
	}
	if gotChat != "chat_id" {
		t.Fatalf("receive_id_type = %q", gotChat)
	}
	if gotUUID != "uuid-1" {
		t.Fatalf("uuid = %q", gotUUID)
	}
	if gotText != "hello" {
		t.Fatalf("text = %q", gotText)
	}
}

func TestSendTextSurfacesBusinessError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t","expire":7200}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":230002,"msg":"bot is not in the chat"}`))
	}))
	defer srv.Close()

	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "s", Timeout: time.Second})
	if err != nil {
		t.Fatalf("new api: %v", err)
	}
	if _, err := api.SendText(context.Background(), "oc-1", "hi", ""); err == nil {
		t.Fatal("expected business error")
	}
}

func TestSendTextParsesRetryAfter(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t","expire":7200}`))
			return
		}
		calls++
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":99991400,"msg":"too many requests"}`))
	}))
	defer srv.Close()

	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "s"})
	if err != nil {
		t.Fatalf("new api: %v", err)
	}
	_, err = api.SendText(context.Background(), "oc-1", "hi", "")
	var chatErr *Error
	if !errors.As(err, &chatErr) {
		t.Fatalf("expected chat error, got %v", err)
	}
	if chatErr.RetryAfter != 7*time.Second {
		t.Fatalf("retry after = %v", chatErr.RetryAfter)
	}
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestLongUUIDIsShortenedDeterministically(t *testing.T) {
	var uuids []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t","expire":7200}`))
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		uuids = append(uuids, body["uuid"])
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"message_id":"om-1"}}`))
	}))
	defer srv.Close()

	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "s"})
	if err != nil {
		t.Fatalf("api: %v", err)
	}
	long := "profile:chat:oc_ab3971f97a2daf37393af6be337d690a:8b0b6b5e-1234-5678-9abc-def012345678"
	for i := 0; i < 2; i++ {
		if _, err := api.SendText(context.Background(), "oc-1", "hi", long); err != nil {
			t.Fatalf("send: %v", err)
		}
	}
	if len(uuids) != 2 {
		t.Fatalf("uuids = %#v", uuids)
	}
	for _, uuid := range uuids {
		if len(uuid) > 50 || !strings.HasPrefix(uuid, "u") {
			t.Fatalf("normalized uuid = %q (len %d)", uuid, len(uuid))
		}
	}
	if uuids[0] != uuids[1] {
		t.Fatalf("idempotency key changed across retries: %q vs %q", uuids[0], uuids[1])
	}
}

func TestMessageThread(t *testing.T) {
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t","expire":7200}`))
			return
		}
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"items":[{"thread_id":"omt_123"}]}}`))
	}))
	defer srv.Close()
	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "s"})
	if err != nil {
		t.Fatalf("api: %v", err)
	}
	thread, err := api.MessageThread(context.Background(), "om-root")
	if err != nil {
		t.Fatalf("thread: %v", err)
	}
	if thread != "omt_123" || path != "/open-apis/im/v1/messages/om-root" || auth != "Bearer t" {
		t.Fatalf("thread=%q path=%q auth=%q", thread, path, auth)
	}
}
