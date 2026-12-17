package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// UpdateCard replaces the content of a previously sent interactive card.
func (a *API) UpdateCard(ctx context.Context, messageID, cardJSON string) error {
	if messageID == "" || cardJSON == "" {
		return fmt.Errorf("chat api: message id and card are required")
	}
	token, err := a.TenantToken(ctx)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(map[string]string{"content": cardJSON})
	if err != nil {
		return fmt.Errorf("chat api: encode card update: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch,
		a.domain+"/open-apis/im/v1/messages/"+url.PathEscape(messageID), bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("chat api: build card update request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("chat api: update card: %w", err)
	}
	defer resp.Body.Close()

	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return fmt.Errorf("chat api: decode card update: %w", err)
	}
	if payload.Code != 0 {
		return &Error{
			Status:     resp.StatusCode,
			Code:       payload.Code,
			Msg:        payload.Msg,
			RetryAfter: retryAfter(resp),
		}
	}
	return nil
}
