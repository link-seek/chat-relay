package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/upstream"
)

const (
	maxInputFiles      = 20
	maxInputFileBytes  = 10 << 20
	maxInputTotalBytes = 24 << 20
)

func encodeAttachments(attachments []chat.Attachment) (string, error) {
	if len(attachments) == 0 {
		return "[]", nil
	}
	encoded, err := json.Marshal(attachments)
	if err != nil {
		return "", fmt.Errorf("encode attachments: %w", err)
	}
	return string(encoded), nil
}

func decodeAttachments(raw string) ([]chat.Attachment, error) {
	if raw == "" || raw == "[]" {
		return nil, nil
	}
	var attachments []chat.Attachment
	if err := json.Unmarshal([]byte(raw), &attachments); err != nil {
		return nil, fmt.Errorf("decode pending attachments: %w", err)
	}
	return attachments, nil
}

// loadAttachments downloads inbound chat files and maps them to upstream input files.
func (b *Bridge) loadAttachments(ctx context.Context, messageID string, attachments []chat.Attachment) ([]upstream.InputFile, error) {
	if len(attachments) == 0 {
		return nil, nil
	}
	if len(attachments) > maxInputFiles {
		return nil, fmt.Errorf("bridge: %d attachments exceed the input limit of %d", len(attachments), maxInputFiles)
	}
	if b.files == nil {
		return nil, errors.New("bridge: file downloader is not configured")
	}
	files := make([]upstream.InputFile, 0, len(attachments))
	total := 0
	for _, attachment := range attachments {
		resource, err := b.files.DownloadMessageResource(ctx, messageID, attachment.Key, attachment.Kind)
		if err != nil {
			return nil, fmt.Errorf("download %s attachment: %w", attachment.Kind, err)
		}
		if len(resource.Data) > maxInputFileBytes {
			return nil, fmt.Errorf("bridge: attachment %q exceeds %d bytes", resource.Filename, maxInputFileBytes)
		}
		total += len(resource.Data)
		if total > maxInputTotalBytes {
			return nil, fmt.Errorf("bridge: attachments exceed the combined limit of %d bytes", maxInputTotalBytes)
		}
		filename := attachment.Name
		if filename == "" {
			filename = resource.Filename
		}
		if filename == "" {
			filename = attachment.Key
		}
		contentType := resource.ContentType
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		files = append(files, upstream.InputFile{
			Filename:  filename,
			MediaType: contentType,
			Data:      resource.Data,
		})
	}
	return files, nil
}
