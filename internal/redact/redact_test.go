package redact

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestRedactStrings(t *testing.T) {
	r := New("super-secret-value", "  ", "omnara_org_v1_abc123def456")
	cases := map[string]string{
		"token=super-secret-value":             "token=" + placeholder,
		"Authorization: Bearer t-abcdef123456": "Authorization: Bearer " + placeholder,
		"key omnara_org_v1_abc123def456 used":  "key " + placeholder + " used",
		"nothing sensitive here":               "nothing sensitive here",
	}
	for in, want := range cases {
		if got := r.Redact(in); got != want {
			t.Fatalf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHandlerRedactsMessageAndAttrs(t *testing.T) {
	buf := &bytes.Buffer{}
	base := slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	logger := slog.New(Wrap(base, New("secret-value")))

	logger.Info("connecting with secret-value", "authorization", "Bearer t-abc123456", "count", 3)
	logger.Error("boom", "error", errors.New("bad secret-value header"))

	output := buf.String()
	if strings.Contains(output, "secret-value") || strings.Contains(output, "t-abc123456") {
		t.Fatalf("secret leaked: %s", output)
	}
	if !strings.Contains(output, placeholder) {
		t.Fatalf("no redaction marker: %s", output)
	}
	if !strings.Contains(output, `"count":3`) {
		t.Fatalf("non-string attributes must survive: %s", output)
	}
}

func TestEmptySecretsAreIgnored(t *testing.T) {
	r := New("", "   ")
	if got := r.Redact("keep me"); got != "keep me" {
		t.Fatalf("empty secret masked text: %q", got)
	}
}
