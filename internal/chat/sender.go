package chat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultDomain is the platform's API origin. The long-connection SDK derives its
// websocket endpoints from the same domain.
const DefaultDomain = "https://open.feishu.cn"

// APIOptions configures the outbound REST client.
type APIOptions struct {
	Domain    string
	AppID     string
	AppSecret string
	Timeout   time.Duration
}

// API is the outbound REST client: cached tenant token plus the calls the relay makes.
type API struct {
	domain    string
	appID     string
	appSecret string
	http      *http.Client

	mu          sync.Mutex
	tenantToken string
	tokenUntil  time.Time
}

// NewAPI builds the REST client. It performs no network access.
func NewAPI(opts APIOptions) (*API, error) {
	if opts.AppID == "" || opts.AppSecret == "" {
		return nil, fmt.Errorf("chat api: app id and secret are required")
	}
	domain := opts.Domain
	if domain == "" {
		domain = DefaultDomain
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	return &API{
		domain:    domain,
		appID:     opts.AppID,
		appSecret: opts.AppSecret,
		http:      &http.Client{Timeout: opts.Timeout},
	}, nil
}

// Error is a non-zero business code from the platform.
type Error struct {
	Status     int
	Code       int
	Msg        string
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	return fmt.Sprintf("chat api %d code=%d: %s", e.Status, e.Code, e.Msg)
}

// TenantToken returns a cached tenant token, refreshing shortly before expiry.
func (a *API) TenantToken(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tenantToken != "" && time.Now().Before(a.tokenUntil) {
		return a.tenantToken, nil
	}

	body, _ := json.Marshal(map[string]string{"app_id": a.appID, "app_secret": a.appSecret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.domain+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("chat api: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("chat api: token request: %w", err)
	}
	defer resp.Body.Close()

	var payload struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", fmt.Errorf("chat api: decode token: %w", err)
	}
	if payload.Code != 0 || payload.TenantAccessToken == "" {
		return "", &Error{Status: resp.StatusCode, Code: payload.Code, Msg: payload.Msg}
	}

	lifetime := time.Duration(payload.Expire) * time.Second
	if lifetime <= 0 {
		lifetime = 2 * time.Hour
	}
	a.tenantToken = payload.TenantAccessToken
	a.tokenUntil = time.Now().Add(lifetime - time.Minute)
	return a.tenantToken, nil
}

// SendText posts a text message to a chat. A non-empty uuid makes the send idempotent.
func (a *API) SendText(ctx context.Context, chatID, text, uuid string) (string, error) {
	content, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return "", fmt.Errorf("chat api: encode content: %w", err)
	}
	return a.sendMessage(ctx, chatID, "text", string(content), uuid)
}

// SendTextThread replies to an existing topic message and keeps the reply in that
// thread. An empty replyTo falls back to a normal chat send.
func (a *API) SendTextThread(ctx context.Context, chatID, replyTo, text, uuid string) (string, error) {
	content, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return "", fmt.Errorf("chat api: encode content: %w", err)
	}
	if replyTo == "" {
		return a.SendText(ctx, chatID, text, uuid)
	}
	return a.replyMessage(ctx, replyTo, "text", string(content), uuid)
}

// replyMessage posts a reply in the thread of replyTo and returns its message id.
func (a *API) replyMessage(ctx context.Context, replyTo, msgType, content, uuid string) (string, error) {
	token, err := a.TenantToken(ctx)
	if err != nil {
		return "", err
	}
	body := map[string]any{
		"reply_in_thread": true,
		"msg_type":        msgType,
		"content":         content,
	}
	if uuid != "" {
		body["uuid"] = normalizeUUID(uuid)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("chat api: encode reply: %w", err)
	}
	path := a.domain + "/open-apis/im/v1/messages/" + url.PathEscape(replyTo) + "/reply"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(encoded))
	if err != nil {
		return "", fmt.Errorf("chat api: build reply request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("chat api: reply message: %w", err)
	}
	defer resp.Body.Close()

	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			MessageID string `json:"message_id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", fmt.Errorf("chat api: decode reply: %w", err)
	}
	if payload.Code != 0 {
		return "", &Error{Status: resp.StatusCode, Code: payload.Code, Msg: payload.Msg, RetryAfter: retryAfter(resp)}
	}
	return payload.Data.MessageID, nil
}

// sendMessage posts one message of any type and returns its message id.
func (a *API) sendMessage(ctx context.Context, chatID, msgType, content, uuid string) (string, error) {
	token, err := a.TenantToken(ctx)
	if err != nil {
		return "", err
	}
	body := map[string]string{
		"receive_id": chatID,
		"msg_type":   msgType,
		"content":    content,
	}
	if uuid != "" {
		body["uuid"] = normalizeUUID(uuid)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("chat api: encode send: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.domain+"/open-apis/im/v1/messages?receive_id_type=chat_id", bytes.NewReader(encoded))
	if err != nil {
		return "", fmt.Errorf("chat api: build send request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("chat api: send message: %w", err)
	}
	defer resp.Body.Close()

	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			MessageID string `json:"message_id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", fmt.Errorf("chat api: decode send: %w", err)
	}
	if payload.Code != 0 {
		return "", &Error{
			Status:     resp.StatusCode,
			Code:       payload.Code,
			Msg:        payload.Msg,
			RetryAfter: retryAfter(resp),
		}
	}
	return payload.Data.MessageID, nil
}

// normalizeUUID keeps platform idempotency keys within the 50-character field limit.
// Long keys (for example profile:<conversation>:<event_id>) are replaced by a stable
// SHA-256-derived key so retries keep the same idempotency.
func normalizeUUID(uuid string) string {
	if len(uuid) <= 50 {
		return uuid
	}
	sum := sha256.Sum256([]byte(uuid))
	return fmt.Sprintf("u%x", sum[:16])
}

// retryAfter reads the platform's backoff hint (seconds or HTTP date).
func retryAfter(resp *http.Response) time.Duration {
	raw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(raw); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(raw); err == nil {
		if wait := time.Until(when); wait > 0 {
			return wait
		}
	}
	return 0
}

// MessageThread returns the thread id of a sent message, used to bind a scheduled
// thread before the first user reply.
func (a *API) MessageThread(ctx context.Context, messageID string) (string, error) {
	if messageID == "" {
		return "", fmt.Errorf("chat api: message id is required")
	}
	token, err := a.TenantToken(ctx)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		a.domain+"/open-apis/im/v1/messages/"+url.PathEscape(messageID), nil)
	if err != nil {
		return "", fmt.Errorf("chat api: build message request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("chat api: get message: %w", err)
	}
	defer resp.Body.Close()
	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []struct {
				ThreadID string `json:"thread_id"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", fmt.Errorf("chat api: decode message: %w", err)
	}
	if payload.Code != 0 {
		return "", &Error{Status: resp.StatusCode, Code: payload.Code, Msg: payload.Msg}
	}
	if len(payload.Data.Items) == 0 || payload.Data.Items[0].ThreadID == "" {
		return "", fmt.Errorf("chat api: message has no thread id")
	}
	return payload.Data.Items[0].ThreadID, nil
}
