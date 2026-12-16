// Package redact keeps credentials out of logs. It masks configured secret values and
// bearer tokens anywhere they would otherwise be printed: messages, attributes, errors.
package redact

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
)

const placeholder = "[redacted]"

var bearerPattern = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]{6,}`)

// Redactor knows the secret values of the running process.
type Redactor struct {
	secrets []string
}

// New builds a redactor. Empty values are ignored so an unset variable cannot mask
// unrelated text.
func New(secrets ...string) *Redactor {
	copyOf := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if trimmed := strings.TrimSpace(secret); trimmed != "" {
			copyOf = append(copyOf, trimmed)
		}
	}
	return &Redactor{secrets: copyOf}
}

// Redact removes secrets and bearer tokens from a string.
func (r *Redactor) Redact(value string) string {
	for _, secret := range r.secrets {
		value = strings.ReplaceAll(value, secret, placeholder)
	}
	return bearerPattern.ReplaceAllString(value, "Bearer "+placeholder)
}

// Handler wraps a slog handler so every record is redacted before it is emitted.
type Handler struct {
	inner    slog.Handler
	redactor *Redactor
}

// Wrap returns a handler that redacts messages and attribute values.
func Wrap(inner slog.Handler, redactor *Redactor) slog.Handler {
	if redactor == nil {
		return inner
	}
	return &Handler{inner: inner, redactor: redactor}
}

// Enabled forwards to the wrapped handler.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

// Handle redacts the record and its attributes, then forwards it.
func (h *Handler) Handle(ctx context.Context, record slog.Record) error {
	clean := slog.NewRecord(record.Time, record.Level, h.redactor.Redact(record.Message), record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		clean.AddAttrs(h.redactAttr(attr))
		return true
	})
	return h.inner.Handle(ctx, clean)
}

// WithAttrs redacts attributes bound to the handler.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		clean = append(clean, h.redactAttr(attr))
	}
	return &Handler{inner: h.inner.WithAttrs(clean), redactor: h.redactor}
}

// WithGroup forwards the group to the wrapped handler.
func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{inner: h.inner.WithGroup(name), redactor: h.redactor}
}

func (h *Handler) redactAttr(attr slog.Attr) slog.Attr {
	switch attr.Value.Kind() {
	case slog.KindString:
		return slog.String(attr.Key, h.redactor.Redact(attr.Value.String()))
	case slog.KindAny:
		if err, ok := attr.Value.Any().(error); ok {
			return slog.String(attr.Key, h.redactor.Redact(err.Error()))
		}
	}
	return attr
}
