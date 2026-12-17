package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUpdateCardPatchesMessageContent(t *testing.T) {
	var method, path, auth, content string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-card","expire":7200}`))
			return
		}
		method = r.Method
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		content = body["content"]
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
	}))
	defer srv.Close()

	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "s"})
	if err != nil {
		t.Fatalf("api: %v", err)
	}
	card := `{"schema":"2.0","body":{"elements":[]}}`
	if err := api.UpdateCard(context.Background(), "om-card-1", card); err != nil {
		t.Fatalf("update: %v", err)
	}
	if method != http.MethodPatch || path != "/open-apis/im/v1/messages/om-card-1" {
		t.Fatalf("request = %s %s", method, path)
	}
	if auth != "Bearer t-card" || content != card {
		t.Fatalf("auth=%q content=%q", auth, content)
	}
}

func TestUpdateCardSurfacesError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t","expire":7200}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":230020,"msg":"message not found"}`))
	}))
	defer srv.Close()

	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "s"})
	if err != nil {
		t.Fatalf("api: %v", err)
	}
	err = api.UpdateCard(context.Background(), "om-x", `{"schema":"2.0"}`)
	if err == nil || !strings.Contains(err.Error(), "message not found") {
		t.Fatalf("expected error, got %v", err)
	}
}
