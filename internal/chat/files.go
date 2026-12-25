package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
)

const (
	maxInboundResourceBytes = 10 << 20 // upstream input cap per file
	maxOutboundFileBytes    = 30 << 20 // platform file message cap
)

// Resource is a message attachment downloaded from the platform.
type Resource struct {
	Filename    string
	ContentType string
	Data        []byte
}

// DownloadMessageResource fetches a file or image attachment referenced by a received
// message. kind is "file" or "image" (the platform's resource type).
func (a *API) DownloadMessageResource(ctx context.Context, messageID, fileKey, kind string) (Resource, error) {
	if messageID == "" || fileKey == "" {
		return Resource{}, fmt.Errorf("chat api: message id and file key are required")
	}
	resourceType := kind
	if resourceType != "image" {
		resourceType = "file"
	}
	token, err := a.TenantToken(ctx)
	if err != nil {
		return Resource{}, err
	}
	path := "/open-apis/im/v1/messages/" + url.PathEscape(messageID) +
		"/resources/" + url.PathEscape(fileKey) + "?type=" + url.QueryEscape(resourceType)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.domain+path, nil)
	if err != nil {
		return Resource{}, fmt.Errorf("chat api: build resource request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := a.http.Do(req)
	if err != nil {
		return Resource{}, fmt.Errorf("chat api: download resource: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var payload struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		code := 0
		msg := strings.TrimSpace(string(body))
		if json.Unmarshal(body, &payload) == nil {
			code = payload.Code
			msg = payload.Msg
		}
		return Resource{}, &Error{Status: resp.StatusCode, Code: code, Msg: msg, RetryAfter: retryAfter(resp)}
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxInboundResourceBytes+1))
	if err != nil {
		return Resource{}, fmt.Errorf("chat api: read resource: %w", err)
	}
	if len(data) > maxInboundResourceBytes {
		return Resource{}, fmt.Errorf("chat api: resource exceeds %d bytes", maxInboundResourceBytes)
	}

	contentType := normalizeContentType(resp.Header.Get("Content-Type"), data)
	filename := filenameFromDisposition(resp.Header.Get("Content-Disposition"))
	if filename == "" {
		filename = fallbackFilename(fileKey, contentType, kind)
	}
	return Resource{Filename: filename, ContentType: contentType, Data: data}, nil
}

func normalizeContentType(header string, data []byte) string {
	if header != "" {
		if mediaType, _, err := mime.ParseMediaType(header); err == nil && mediaType != "" && mediaType != "application/octet-stream" {
			return mediaType
		}
	}
	if len(data) > 0 {
		if detected := http.DetectContentType(data); detected != "application/octet-stream" {
			if mediaType, _, err := mime.ParseMediaType(detected); err == nil && mediaType != "" {
				return mediaType
			}
			return detected
		}
	}
	return "application/octet-stream"
}

func filenameFromDisposition(header string) string {
	if strings.TrimSpace(header) == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	name := params["filename"]
	if name == "" {
		return ""
	}
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" {
		return ""
	}
	return name
}

func fallbackFilename(key, contentType, kind string) string {
	base := key
	if base == "" {
		base = kind
	}
	if exts, err := mime.ExtensionsByType(contentType); err == nil && len(exts) > 0 {
		return base + exts[0]
	}
	return base
}

// SendFile uploads bytes as a platform file and posts a file message.
func (a *API) SendFile(ctx context.Context, chatID, filename, contentType string, data []byte, uuid string) (string, error) {
	if chatID == "" || len(data) == 0 {
		return "", fmt.Errorf("chat api: chat id and file data are required")
	}
	if len(data) > maxOutboundFileBytes {
		return "", fmt.Errorf("chat api: file exceeds %d bytes", maxOutboundFileBytes)
	}
	if filename == "" {
		filename = fallbackFilename("artifact", contentType, "file")
	}
	fileKey, err := a.UploadFile(ctx, filename, data)
	if err != nil {
		return "", err
	}
	content, err := json.Marshal(map[string]string{"file_key": fileKey})
	if err != nil {
		return "", fmt.Errorf("chat api: encode file content: %w", err)
	}
	return a.sendMessage(ctx, chatID, "file", string(content), uuid)
}

// SendFileThread uploads bytes and replies with the file inside the thread of replyTo.
func (a *API) SendFileThread(ctx context.Context, chatID, replyTo, filename, contentType string, data []byte, uuid string) (string, error) {
	if replyTo == "" {
		return a.SendFile(ctx, chatID, filename, contentType, data, uuid)
	}
	if len(data) == 0 {
		return "", fmt.Errorf("chat api: file data is required")
	}
	if len(data) > maxOutboundFileBytes {
		return "", fmt.Errorf("chat api: file exceeds %d bytes", maxOutboundFileBytes)
	}
	if filename == "" {
		filename = fallbackFilename("artifact", contentType, "file")
	}
	fileKey, err := a.UploadFile(ctx, filename, data)
	if err != nil {
		return "", err
	}
	content, err := json.Marshal(map[string]string{"file_key": fileKey})
	if err != nil {
		return "", fmt.Errorf("chat api: encode file content: %w", err)
	}
	return a.replyMessage(ctx, replyTo, "file", string(content), uuid)
}

// UploadFile posts one file to the platform's resource endpoint and returns its key.
func (a *API) UploadFile(ctx context.Context, filename string, data []byte) (string, error) {
	token, err := a.TenantToken(ctx)
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("file_type", "stream"); err != nil {
		return "", fmt.Errorf("chat api: encode upload field: %w", err)
	}
	if err := writer.WriteField("file_name", filename); err != nil {
		return "", fmt.Errorf("chat api: encode upload filename: %w", err)
	}
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return "", fmt.Errorf("chat api: create upload part: %w", err)
	}
	if _, err := part.Write(data); err != nil {
		return "", fmt.Errorf("chat api: write upload data: %w", err)
	}
	if err := writer.Close(); err != nil {
		return "", fmt.Errorf("chat api: close upload body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.domain+"/open-apis/im/v1/files", &body)
	if err != nil {
		return "", fmt.Errorf("chat api: build upload request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("chat api: upload file: %w", err)
	}
	defer resp.Body.Close()

	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			FileKey string `json:"file_key"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", fmt.Errorf("chat api: decode upload: %w", err)
	}
	if payload.Code != 0 || payload.Data.FileKey == "" {
		return "", &Error{
			Status:     resp.StatusCode,
			Code:       payload.Code,
			Msg:        payload.Msg,
			RetryAfter: retryAfter(resp),
		}
	}
	return payload.Data.FileKey, nil
}
