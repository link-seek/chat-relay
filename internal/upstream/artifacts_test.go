package upstream

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
)

func TestLaunchWithFilesSendsMediaBlocks(t *testing.T) {
	var got capture
	c := capturingServer(t, &got, http.StatusCreated, `{"agent":{"id":"agt_media"}}`)

	agent, err := c.Launch(context.Background(), LaunchRequest{
		ProfileID: "aprf_1",
		Name:      "relay",
		Text:      "look at this",
		Files: []InputFile{{
			Filename:  "chart.png",
			MediaType: "image/png",
			Data:      []byte("PNGDATA"),
		}},
		Actor: Actor{TenantID: "chat", UserID: "u1"},
	})
	if err != nil || agent.ID != "agt_media" {
		t.Fatalf("launch = %#v, %v", agent, err)
	}
	initial, ok := got.body["initial_input"].(map[string]any)
	if !ok {
		t.Fatalf("initial_input missing: %#v", got.body)
	}
	blocks, ok := initial["content_blocks"].([]any)
	if !ok || len(blocks) != 2 {
		t.Fatalf("blocks = %#v", initial["content_blocks"])
	}
	textBlock, _ := blocks[0].(map[string]any)
	if textBlock["type"] != "text" || textBlock["text"] != "look at this" {
		t.Fatalf("text block = %#v", blocks[0])
	}
	mediaBlock, _ := blocks[1].(map[string]any)
	if mediaBlock["type"] != "media" || mediaBlock["media_type"] != "image/png" || mediaBlock["filename"] != "chart.png" {
		t.Fatalf("media block = %#v", blocks[1])
	}
	if mediaBlock["data"] != base64.StdEncoding.EncodeToString([]byte("PNGDATA")) {
		t.Fatalf("media data = %v", mediaBlock["data"])
	}
}

func TestSendInputWithFilesSendsMediaBlocks(t *testing.T) {
	var got capture
	c := capturingServer(t, &got, http.StatusCreated, `{}`)

	err := c.SendInput(context.Background(), "agt_1", "", Actor{TenantID: "chat", UserID: "u1"}, "input:evt-file",
		InputFile{Filename: "notes.txt", MediaType: "text/plain", Data: []byte("hello")})
	if err != nil {
		t.Fatalf("send input: %v", err)
	}
	if got.path != "/orgs/org1/projects/proj1/agents/agt_1/inputs" {
		t.Fatalf("path = %s", got.path)
	}
	blocks, ok := got.body["content_blocks"].([]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("blocks = %#v", got.body["content_blocks"])
	}
	block, _ := blocks[0].(map[string]any)
	if block["type"] != "media" || block["filename"] != "notes.txt" || block["media_type"] != "text/plain" {
		t.Fatalf("block = %#v", block)
	}
	if block["data"] != base64.StdEncoding.EncodeToString([]byte("hello")) {
		t.Fatalf("data = %v", block["data"])
	}
}

func TestEventArtifactIDs(t *testing.T) {
	event := Event{Blocks: []Block{
		{Type: "text", Text: "see file"},
		{Type: "media_ref", ArtifactID: "art_1"},
		{Type: "media_ref", ArtifactID: "art_1"},
		{Type: "media_ref", ArtifactID: "art_2"},
		{Type: "structured_data"},
	}}
	ids := event.ArtifactIDs()
	if len(ids) != 2 || ids[0] != "art_1" || ids[1] != "art_2" {
		t.Fatalf("artifact ids = %#v", ids)
	}
}

func TestDownloadArtifactFetchesMetadataAndContent(t *testing.T) {
	var paths []string
	var auths []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		auths = append(auths, r.Header.Get("Authorization"))
		if strings.HasSuffix(r.URL.Path, "/content") {
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-bytes"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"art_1","content_type":"application/pdf","filename":"eu.pdf","size_bytes":10}`))
	})

	file, err := c.DownloadArtifact(context.Background(), "agt_1", "art_1")
	if err != nil {
		t.Fatalf("download artifact: %v", err)
	}
	if file.Filename != "eu.pdf" || file.ContentType != "application/pdf" || string(file.Data) != "%PDF-bytes" {
		t.Fatalf("artifact file = %#v", file)
	}
	wantMeta := "/orgs/org1/projects/proj1/agents/agt_1/artifacts/art_1"
	wantContent := wantMeta + "/content"
	if len(paths) != 2 || paths[0] != wantMeta || paths[1] != wantContent {
		t.Fatalf("paths = %#v", paths)
	}
	for _, auth := range auths {
		if auth != "Bearer tok" {
			t.Fatalf("auth = %q", auth)
		}
	}
}

func TestArtifactContentRejectsOversize(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("1234"))
	})
	if _, err := c.ArtifactContent(context.Background(), "agt_1", "art_1", 3); err == nil {
		t.Fatal("expected oversize error")
	}
}
