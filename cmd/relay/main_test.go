package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/link-seek/chat-relay/internal/redact"
	"github.com/link-seek/chat-relay/internal/store"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestProbeEndpoints(t *testing.T) {
	h := probeHandler(testStore(t))

	cases := []struct {
		path   string
		status int
		body   string
	}{
		{"/healthz", http.StatusOK, "ok"},
		{"/readyz", http.StatusOK, "ready"},
		{"/", http.StatusNotFound, ""},
		{"/metrics", http.StatusNotFound, ""},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.status {
			t.Fatalf("%s status = %d, want %d", tc.path, rec.Code, tc.status)
		}
		if tc.body != "" {
			if got := rec.Body.String(); len(got) < len(tc.body) || got[:len(tc.body)] != tc.body {
				t.Fatalf("%s body = %q", tc.path, got)
			}
		}
	}
}

func TestProbeReadyFailsOnClosedStore(t *testing.T) {
	st := testStore(t)
	if err := st.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	rec := httptest.NewRecorder()
	probeHandler(st).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz on closed store = %d", rec.Code)
	}
}

func TestReconcileOnceSweepsRunningAgents(t *testing.T) {
	ctx := context.Background()
	calls := map[string]int{}
	pool := &workerPool{
		ctx:     ctx,
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		running: map[string]struct{}{"agent-a": {}, "agent-b": {}},
		reconcile: func(_ context.Context, agentID string) error {
			calls[agentID]++
			return nil
		},
	}
	pool.reconcileOnce()
	if calls["agent-a"] != 1 || calls["agent-b"] != 1 {
		t.Fatalf("calls = %#v", calls)
	}
}

func TestNewLoggerRedactsSecrets(t *testing.T) {
	var buf bytes.Buffer
	base := slog.NewJSONHandler(&buf, nil)
	logger := slog.New(redact.Wrap(base, redact.New("chat-secret", "upstream-token")))
	logger.Info("token upstream-token", "authorization", "Bearer chat-secret")
	out := buf.String()
	if strings.Contains(out, "upstream-token") || strings.Contains(out, "chat-secret") {
		t.Fatalf("secret leaked: %s", out)
	}
}
