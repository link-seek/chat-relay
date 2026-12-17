package chat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseMessageEventFileAndImage(t *testing.T) {
	filePayload := []byte(`{
		"header":{"event_id":"evt-file"},
		"event":{"sender":{"sender_id":{"open_id":"ou_owner"},"sender_type":"user"},
			"message":{"message_id":"om-file","chat_id":"oc-dm","chat_type":"p2p","message_type":"file",
				"content":"{\"file_key\":\"file_v2_1\",\"file_name\":\"report.pdf\"}"}}
	}`)
	msg, err := ParseMessageEvent(filePayload)
	if err != nil {
		t.Fatalf("parse file: %v", err)
	}
	if msg.Text != "" || len(msg.Attachments) != 1 {
		t.Fatalf("file message = %#v", msg)
	}
	if msg.Attachments[0].Kind != "file" || msg.Attachments[0].Key != "file_v2_1" || msg.Attachments[0].Name != "report.pdf" {
		t.Fatalf("file attachment = %#v", msg.Attachments[0])
	}
	if !msg.HasContent() || msg.ConversationKey() != "dm:oc-dm" {
		t.Fatalf("routing = %q content=%v", msg.ConversationKey(), msg.HasContent())
	}

	imagePayload := []byte(`{
		"header":{"event_id":"evt-img"},
		"event":{"sender":{"sender_id":{"open_id":"ou_owner"},"sender_type":"user"},
			"message":{"message_id":"om-img","chat_id":"oc-1","chat_type":"group","message_type":"image",
				"content":"{\"image_key\":\"img_v2_1\"}",
				"mentions":[{"key":"@_user_1","name":"relay","id":{"open_id":"ou_bot"}}]}}
	}`)
	msg, err = ParseMessageEvent(imagePayload)
	if err != nil {
		t.Fatalf("parse image: %v", err)
	}
	if len(msg.Attachments) != 1 || msg.Attachments[0].Kind != "image" || msg.Attachments[0].Key != "img_v2_1" {
		t.Fatalf("image attachment = %#v", msg.Attachments)
	}
}

func TestDownloadMessageResource(t *testing.T) {
	var gotAuth, gotPath, gotType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-1","expire":7200}`))
		case "/open-apis/im/v1/messages/om-1/resources/file_v2_1":
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			gotType = r.URL.Query().Get("type")
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `attachment; filename="report.pdf"`)
			_, _ = w.Write([]byte("%PDF-1.7"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "s"})
	if err != nil {
		t.Fatalf("new api: %v", err)
	}
	res, err := api.DownloadMessageResource(context.Background(), "om-1", "file_v2_1", "file")
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if gotAuth != "Bearer t-1" || gotPath != "/open-apis/im/v1/messages/om-1/resources/file_v2_1" || gotType != "file" {
		t.Fatalf("request auth=%q path=%q type=%q", gotAuth, gotPath, gotType)
	}
	if res.Filename != "report.pdf" || res.ContentType != "application/pdf" || string(res.Data) != "%PDF-1.7" {
		t.Fatalf("resource = %#v", res)
	}

	if _, err := api.DownloadMessageResource(context.Background(), "om-1", "img_1", "image"); err == nil {
		t.Fatal("expected 404 error")
	}
}

func TestSendFileUploadsAndPostsFileMessage(t *testing.T) {
	var uploadAuth, uploadName, uploadType, uploadData string
	var sentType, sentUUID string
	var sentContent map[string]string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-file","expire":7200}`))
		case "/open-apis/im/v1/files":
			uploadAuth = r.Header.Get("Authorization")
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			uploadName = r.FormValue("file_name")
			uploadType = r.FormValue("file_type")
			file, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			data, _ := io.ReadAll(file)
			_ = file.Close()
			uploadData = string(data)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"file_key":"file_v2_uploaded"}}`))
		case "/open-apis/im/v1/messages":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			sentType = body["msg_type"]
			sentUUID = body["uuid"]
			_ = json.Unmarshal([]byte(body["content"]), &sentContent)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"message_id":"om-file-out"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "s"})
	if err != nil {
		t.Fatalf("new api: %v", err)
	}
	id, err := api.SendFile(context.Background(), "oc-1", "report.pdf", "application/pdf", []byte("%PDF"), "uuid-file")
	if err != nil {
		t.Fatalf("send file: %v", err)
	}
	if id != "om-file-out" {
		t.Fatalf("message id = %q", id)
	}
	if uploadAuth != "Bearer t-file" || uploadName != "report.pdf" || uploadType != "stream" || uploadData != "%PDF" {
		t.Fatalf("upload auth=%q name=%q type=%q data=%q", uploadAuth, uploadName, uploadType, uploadData)
	}
	if sentType != "file" || sentUUID != "uuid-file" || sentContent["file_key"] != "file_v2_uploaded" {
		t.Fatalf("send type=%q uuid=%q content=%#v", sentType, sentUUID, sentContent)
	}
}

func TestSendFileSurfacesUploadError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t","expire":7200}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":234005,"msg":"no permission to upload"}`))
	}))
	defer srv.Close()

	api, err := NewAPI(APIOptions{Domain: srv.URL, AppID: "id", AppSecret: "s"})
	if err != nil {
		t.Fatalf("new api: %v", err)
	}
	_, err = api.SendFile(context.Background(), "oc-1", "a.bin", "application/octet-stream", []byte("x"), "u")
	if err == nil || !strings.Contains(err.Error(), "no permission") {
		t.Fatalf("expected upload error, got %v", err)
	}
}
