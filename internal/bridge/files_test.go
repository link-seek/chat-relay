package bridge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/upstream"
)

type fakeDownloader struct {
	resources map[string]chat.Resource
	calls     []string
	err       error
}

func (f *fakeDownloader) DownloadMessageResource(_ context.Context, messageID, fileKey, kind string) (chat.Resource, error) {
	f.calls = append(f.calls, messageID+":"+fileKey+":"+kind)
	if f.err != nil {
		return chat.Resource{}, f.err
	}
	resource, ok := f.resources[fileKey]
	if !ok {
		return chat.Resource{}, errors.New("resource not found")
	}
	return resource, nil
}

func TestInboundAttachmentsReachLaunchAndInput(t *testing.T) {
	ctx := context.Background()
	b, agents, _, _ := newTestBridge(t)
	downloader := &fakeDownloader{resources: map[string]chat.Resource{
		"img_1":  {Filename: "photo.png", ContentType: "image/png", Data: []byte("PNGDATA")},
		"file_1": {Filename: "notes.txt", ContentType: "text/plain", Data: []byte("hello")},
	}}
	b.files = downloader

	first := chat.Message{
		EventID: "evt-file-1", ChatID: "oc-dm", ChatType: "p2p", MessageID: "om-file-1",
		SenderID: "ou_user", SenderType: "user",
		Attachments: []chat.Attachment{
			{Kind: "image", Key: "img_1"},
			{Kind: "file", Key: "file_1", Name: "notes.txt"},
		},
	}
	if err := b.HandleMessage(ctx, first); err != nil {
		t.Fatalf("handle attachment launch: %v", err)
	}
	if agents.launchCalls != 1 || len(agents.launches[0].Files) != 2 {
		t.Fatalf("launch calls=%d files=%#v", agents.launchCalls, agents.launches)
	}
	if agents.launches[0].Text != "" {
		t.Fatalf("launch text = %q", agents.launches[0].Text)
	}
	launchedFiles := agents.launches[0].Files
	if launchedFiles[0].Filename != "photo.png" || launchedFiles[0].MediaType != "image/png" || string(launchedFiles[0].Data) != "PNGDATA" {
		t.Fatalf("image input = %#v", launchedFiles[0])
	}
	if launchedFiles[1].Filename != "notes.txt" || launchedFiles[1].MediaType != "text/plain" || string(launchedFiles[1].Data) != "hello" {
		t.Fatalf("file input = %#v", launchedFiles[1])
	}

	second := chat.Message{
		EventID: "evt-file-2", ChatID: "oc-dm", ChatType: "p2p", MessageID: "om-file-2",
		SenderID: "ou_user", SenderType: "user", Text: "and this",
		Attachments: []chat.Attachment{{Kind: "file", Key: "file_1"}},
	}
	if err := b.HandleMessage(ctx, second); err != nil {
		t.Fatalf("handle attachment input: %v", err)
	}
	if agents.inputCalls != 1 || len(agents.inputsFiles[0]) != 1 {
		t.Fatalf("input calls=%d files=%#v", agents.inputCalls, agents.inputsFiles)
	}
	if agents.inputs[0] != "and this" || agents.inputsFiles[0][0].Filename != "notes.txt" {
		t.Fatalf("input = %q files=%#v", agents.inputs[0], agents.inputsFiles[0])
	}
	if len(downloader.calls) != 3 {
		t.Fatalf("download calls = %#v", downloader.calls)
	}
	if downloader.calls[0] != "om-file-1:img_1:image" || downloader.calls[1] != "om-file-1:file_1:file" {
		t.Fatalf("download calls = %#v", downloader.calls)
	}
}

func TestProfileSelectionDefersAttachmentDownload(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, _ := newTestBridge(t)
	b.profiles = []ProfileOption{{Name: "chat", ID: "aprf_chat"}, {Name: "research", ID: "aprf_research"}}
	b.operators = []string{"ou_operator"}
	downloader := &fakeDownloader{resources: map[string]chat.Resource{
		"file_1": {Filename: "data.csv", ContentType: "text/csv", Data: []byte("a,b")},
	}}
	b.files = downloader

	msg := chat.Message{
		EventID: "evt-pick-file", ChatID: "oc-dm", ChatType: "p2p", MessageID: "om-pick-file",
		SenderID: "ou_user", SenderType: "user",
		Attachments: []chat.Attachment{{Kind: "file", Key: "file_1"}},
	}
	if err := b.HandleMessage(ctx, msg); err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if agents.launchCalls != 0 || len(downloader.calls) != 0 {
		t.Fatalf("downloaded or launched before selection")
	}
	_, cards := sender.Cards()
	if len(cards) != 1 || !strings.Contains(cards[0], "aprf_research") {
		t.Fatalf("cards = %#v", cards)
	}

	action := chat.CardAction{
		EventID: "card-file", OperatorID: "ou_operator",
		Value: map[string]string{
			"action":       "select_profile",
			"conversation": "dm:oc-dm",
			"profile_id":   "aprf_research",
		},
	}
	if err := b.HandleCardAction(ctx, action); err != nil {
		t.Fatalf("select profile: %v", err)
	}
	if agents.launchCalls != 1 || len(agents.launches[0].Files) != 1 {
		t.Fatalf("launch calls=%d launches=%#v", agents.launchCalls, agents.launches)
	}
	if agents.launches[0].Files[0].Filename != "data.csv" || string(agents.launches[0].Files[0].Data) != "a,b" {
		t.Fatalf("launched files = %#v", agents.launches[0].Files)
	}
	if len(downloader.calls) != 1 || downloader.calls[0] != "om-pick-file:file_1:file" {
		t.Fatalf("download calls = %#v", downloader.calls)
	}
}

func TestReplyArtifactQueuesAndSendsFile(t *testing.T) {
	ctx := context.Background()
	b, agents, sender, _ := newTestBridge(t)
	agents.artifacts = map[string]upstream.ArtifactFile{
		"art_1": {Filename: "eu.pdf", ContentType: "application/pdf", Data: []byte("%PDF")},
	}
	if err := b.HandleMessage(ctx, groupMessage("evt-seed", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-seed"
	if err := b.ReplyArtifact(ctx, agentID, "art_1", "art:art_1:9"); err != nil {
		t.Fatalf("reply artifact: %v", err)
	}
	if files := sender.Files(); len(files) != 0 {
		t.Fatalf("file sent before flush: %#v", files)
	}
	if sent, err := b.FlushOutbox(ctx); err != nil || sent != 1 {
		t.Fatalf("flush sent=%d err=%v", sent, err)
	}
	files := sender.Files()
	if len(files) != 1 {
		t.Fatalf("files = %#v", files)
	}
	if files[0].ChatID != "oc-1" || files[0].Filename != "eu.pdf" || files[0].ContentType != "application/pdf" ||
		string(files[0].Data) != "%PDF" || files[0].UUID != "art:art_1:9" {
		t.Fatalf("sent file = %#v", files[0])
	}
}

func TestStreamArtifactRepliesWithFile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	streamer := &fakeStreamer{script: [][]upstream.Frame{{
		{Event: "model_output", ID: "5", Data: `{"sequence":5,"event_kind":"model_output","content_blocks":[{"type":"text","text":"here it is"},{"type":"media_ref","artifact_id":"art_2"}]}`},
	}}}
	b, agents, sender, _ := newTestBridge(t)
	agents.artifacts = map[string]upstream.ArtifactFile{
		"art_2": {Filename: "result.csv", ContentType: "text/csv", Data: []byte("x,y")},
	}
	b.streamer = streamer
	b.backoff = 10 * time.Millisecond
	if err := b.HandleMessage(ctx, groupMessage("evt-art", "om-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	agentID := "agt_launch:chat:oc-1:evt-art"

	done := make(chan struct{})
	go func() {
		_ = b.RunStream(ctx, agentID)
		close(done)
	}()
	waitForOutbox(t, b, 2)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		seq, err := b.store.Cursor(context.Background(), agentID)
		if err != nil {
			t.Fatalf("cursor: %v", err)
		}
		if seq >= 5 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if _, err := b.FlushOutbox(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	_, sent := sender.Sent()
	if len(sent) != 1 || sent[0] != "here it is" {
		t.Fatalf("texts = %#v", sent)
	}
	files := sender.Files()
	if len(files) != 1 || files[0].Filename != "result.csv" || string(files[0].Data) != "x,y" {
		t.Fatalf("files = %#v", files)
	}
	seq, err := b.store.Cursor(context.Background(), agentID)
	if err != nil || seq != 5 {
		t.Fatalf("cursor = %d, %v", seq, err)
	}
}
