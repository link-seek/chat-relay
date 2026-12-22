// Package upstream speaks to the agent platform's public API: launch an agent, feed it
// input, read its event timeline (page or stream), and resolve interactions.
//
// The relay deliberately uses plain HTTP here instead of a generated client: the payloads
// it must control (idempotency keys, actors, answer forms) are exactly the ones a
// generated builder obscures.
package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Actor attributes a message to the person who sent it.
type Actor struct {
	TenantID string `json:"provider_tenant_id"`
	UserID   string `json:"provider_user_id"`
}

// Block is one content block on an input or an event. Inputs use text and media
// blocks; events carry text plus media_ref pointers to stored artifacts.
type Block struct {
	Type       string `json:"type"`
	Text       string `json:"text,omitempty"`
	ArtifactID string `json:"artifact_id,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	Filename   string `json:"filename,omitempty"`
	Data       string `json:"data,omitempty"`
}

// TextBlock is kept as the text-only alias used by older call sites and tests.
type TextBlock = Block

// InputFile is an attachment to send with a message or initial input.
type InputFile struct {
	Filename  string
	MediaType string
	Data      []byte
}

// InputBlocks builds the content_blocks array for text and optional attachments.
func InputBlocks(text string, files []InputFile) []Block {
	blocks := make([]Block, 0, len(files)+1)
	if text != "" {
		blocks = append(blocks, Block{Type: "text", Text: text})
	}
	for _, file := range files {
		blocks = append(blocks, Block{
			Type:      "media",
			MediaType: file.MediaType,
			Filename:  file.Filename,
			Data:      base64.StdEncoding.EncodeToString(file.Data),
		})
	}
	return blocks
}

// Event is one timeline entry.
type Event struct {
	Sequence int64   `json:"sequence"`
	Kind     string  `json:"event_kind"`
	Blocks   []Block `json:"content_blocks"`
}

// Text concatenates the visible text blocks of an event. Reasoning and tool-call blocks
// are model-internal and must never be delivered to a chat.
func (e Event) Text() string {
	var b strings.Builder
	for _, blk := range e.Blocks {
		if blk.Type != "text" {
			continue
		}
		b.WriteString(blk.Text)
	}
	return b.String()
}

// ArtifactIDs lists the media_ref artifact ids on an event, in order and without
// duplicates.
func (e Event) ArtifactIDs() []string {
	seen := make(map[string]bool)
	var ids []string
	for _, block := range e.Blocks {
		if block.Type != "media_ref" || block.ArtifactID == "" || seen[block.ArtifactID] {
			continue
		}
		seen[block.ArtifactID] = true
		ids = append(ids, block.ArtifactID)
	}
	return ids
}

// QuestionOption is one selectable answer.
type QuestionOption struct {
	Label      string `json:"label"`
	AllowsText bool   `json:"allows_text"`
}

// Question is one prompt inside an interaction form.
type Question struct {
	Prompt   string           `json:"prompt"`
	Multiple bool             `json:"multiple"`
	Options  []QuestionOption `json:"options"`
}

// ContextPair is a label/value row shown with an interaction.
type ContextPair struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// FormRequest is the renderable part of an interaction.
type FormRequest struct {
	Title     string        `json:"title"`
	Context   []ContextPair `json:"context"`
	Questions []Question    `json:"questions"`
}

// Interaction is a permission request or a question waiting for a human.
type Interaction struct {
	ID      string      `json:"id"`
	AgentID string      `json:"agent_id"`
	Kind    string      `json:"interaction_kind"`
	State   string      `json:"state"`
	Request FormRequest `json:"request"`
}

// Answer is one resolved question, by option index.
type Answer struct {
	OptionIndices []int  `json:"option_indices"`
	Text          string `json:"text,omitempty"`
}

// Agent is the subset of a launched agent the relay needs.
type Agent struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// LaunchRequest describes a new agent for a conversation.
type LaunchRequest struct {
	ProfileID      string
	Name           string
	Text           string
	Files          []InputFile
	Actor          Actor
	IdempotencyKey string
}

// APIError carries the upstream status and error code.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("upstream %d %s: %s", e.Status, e.Code, e.Message)
}

// IsStatus reports whether err is an APIError with the given status code.
func IsStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == status
}

// Client talks to one project.
type Client struct {
	base     string // base URL including the org/project prefix
	token    string
	http     *http.Client
	streamer *http.Client
}

// Options are the connection settings for a client.
type Options struct {
	BaseURL   string
	OrgID     string
	ProjectID string
	Token     string
	// Timeout applies to ordinary calls; the event stream never times out on its own.
	Timeout time.Duration
}

// New builds a client for one project.
func New(opts Options) (*Client, error) {
	if opts.BaseURL == "" || opts.OrgID == "" || opts.ProjectID == "" || opts.Token == "" {
		return nil, errors.New("upstream: base url, org, project and token are required")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	base := strings.TrimRight(opts.BaseURL, "/") + "/orgs/" + url.PathEscape(opts.OrgID) +
		"/projects/" + url.PathEscape(opts.ProjectID)
	return &Client{
		base:     base,
		token:    opts.Token,
		http:     &http.Client{Timeout: opts.Timeout},
		streamer: &http.Client{},
	}, nil
}

// Launch creates an agent. Replaying the same idempotency key returns the existing agent.
func (c *Client) Launch(ctx context.Context, req LaunchRequest) (Agent, error) {
	body := map[string]any{
		"profile": req.ProfileID,
		"name":    req.Name,
		"initial_input": map[string]any{
			"content_blocks": InputBlocks(req.Text, req.Files),
			"actor":          req.Actor,
		},
	}
	var out struct {
		Agent Agent `json:"agent"`
	}
	headers := map[string]string{}
	if req.IdempotencyKey != "" {
		headers["Idempotency-Key"] = req.IdempotencyKey
	}
	if err := c.doJSON(ctx, http.MethodPost, "/agents", body, headers, &out); err != nil {
		return Agent{}, err
	}
	if out.Agent.ID == "" {
		return Agent{}, errors.New("upstream: launch returned no agent id")
	}
	return out.Agent, nil
}

// SendInput posts a message to an existing agent, optionally with file attachments.
// A 409 means the same idempotency key was already accepted; callers treat it as success.
func (c *Client) SendInput(ctx context.Context, agentID, text string, actor Actor, idempotencyKey string, files ...InputFile) error {
	body := map[string]any{
		"content_blocks": InputBlocks(text, files),
		"actor":          actor,
	}
	headers := map[string]string{}
	if idempotencyKey != "" {
		headers["Idempotency-Key"] = idempotencyKey
	}
	return c.doJSON(ctx, http.MethodPost, "/agents/"+url.PathEscape(agentID)+"/inputs", body, headers, nil)
}

// Events reads a page of the timeline after the given sequence.
func (c *Client) Events(ctx context.Context, agentID string, after int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out struct {
		Data []Event `json:"data"`
	}
	path := "/agents/" + url.PathEscape(agentID) + "/events?after_sequence=" +
		strconv.FormatInt(after, 10) + "&limit=" + strconv.Itoa(limit)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// OpenInteractions lists interactions still waiting for a human.
func (c *Client) OpenInteractions(ctx context.Context, agentID string) ([]Interaction, error) {
	var out struct {
		Data []Interaction `json:"data"`
	}
	path := "/agents/" + url.PathEscape(agentID) + "/interactions?state=open&include_subagents=true"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// AllInteractions lists interactions in any state (open, resolved, canceled). It is
// used to close stale cards and refresh a card after a first-writer-wins conflict.
func (c *Client) AllInteractions(ctx context.Context, agentID string) ([]Interaction, error) {
	var out struct {
		Data []Interaction `json:"data"`
	}
	path := "/agents/" + url.PathEscape(agentID) + "/interactions?include_subagents=true"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// ToolCall is one ready custom-tool call waiting for the relay worker.
type ToolCall struct {
	ID      string         `json:"id"`
	AgentID string         `json:"agent_id"`
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	State   string         `json:"state"`
	Input   map[string]any `json:"input"`
}

// ToolResult is submitted for one ready custom-tool call.
type ToolResult struct {
	Outcome       string  `json:"outcome"`
	ContentBlocks []Block `json:"content_blocks"`
}

// ReadyToolCalls lists project-wide custom tool calls whose permission check has passed.
func (c *Client) ReadyToolCalls(ctx context.Context) ([]ToolCall, error) {
	var out struct {
		Data []ToolCall `json:"data"`
	}
	path := "/tool-calls?state=ready&type=custom&limit=50"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// SubmitToolCallResult returns the result for a custom tool call. First result wins.
func (c *Client) SubmitToolCallResult(ctx context.Context, agentID, toolCallID string, result ToolResult) error {
	path := "/agents/" + url.PathEscape(agentID) + "/tool-calls/" + url.PathEscape(toolCallID) + "/result"
	return c.doJSON(ctx, http.MethodPost, path, result, nil, nil)
}

// Resolve answers an interaction. Resolution is first writer wins: a conflicting replay
// surfaces as a 409 APIError.
func (c *Client) Resolve(ctx context.Context, agentID, interactionID string, answers []Answer, actor Actor) (Interaction, error) {
	body := map[string]any{"answers": answers, "actor": actor}
	var out Interaction
	path := "/agents/" + url.PathEscape(agentID) + "/interactions/" + url.PathEscape(interactionID) + "/resolve"
	if err := c.doJSON(ctx, http.MethodPost, path, body, nil, &out); err != nil {
		return Interaction{}, err
	}
	return out, nil
}

// Artifact is the metadata of a stored media artifact.
type Artifact struct {
	ID          string `json:"id"`
	ContentType string `json:"content_type"`
	Filename    string `json:"filename"`
	SizeBytes   int64  `json:"size_bytes"`
}

// ArtifactFile is a downloaded artifact ready to send to chat.
type ArtifactFile struct {
	Filename    string
	ContentType string
	Data        []byte
}

const maxArtifactBytes = maxFileMessageBytes

// maxFileMessageBytes matches the chat platform's per-file limit.
const maxFileMessageBytes = 30 << 20

// Artifact fetches artifact metadata for an agent.
func (c *Client) Artifact(ctx context.Context, agentID, artifactID string) (Artifact, error) {
	var out Artifact
	path := "/agents/" + url.PathEscape(agentID) + "/artifacts/" + url.PathEscape(artifactID)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return Artifact{}, err
	}
	return out, nil
}

// ArtifactContent downloads artifact bytes, refusing anything above maxBytes.
func (c *Client) ArtifactContent(ctx context.Context, agentID, artifactID string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = maxArtifactBytes
	}
	path := "/agents/" + url.PathEscape(agentID) + "/artifacts/" + url.PathEscape(artifactID) + "/content"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, fmt.Errorf("upstream: build artifact request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("upstream: get artifact content: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, decodeError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("upstream: read artifact content: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("upstream: artifact exceeds %d bytes", maxBytes)
	}
	return data, nil
}

// DownloadArtifact resolves an artifact's metadata and bytes in one call.
func (c *Client) DownloadArtifact(ctx context.Context, agentID, artifactID string) (ArtifactFile, error) {
	meta, err := c.Artifact(ctx, agentID, artifactID)
	if err != nil {
		return ArtifactFile{}, err
	}
	if meta.SizeBytes > maxArtifactBytes {
		return ArtifactFile{}, fmt.Errorf("upstream: artifact is %d bytes (limit %d)", meta.SizeBytes, maxArtifactBytes)
	}
	data, err := c.ArtifactContent(ctx, agentID, artifactID, maxArtifactBytes)
	if err != nil {
		return ArtifactFile{}, err
	}
	filename := meta.Filename
	if filename == "" {
		filename = artifactID
	}
	contentType := meta.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	return ArtifactFile{Filename: filename, ContentType: contentType, Data: data}, nil
}

// Frame is one server-sent-event frame from the timeline stream.
type Frame struct {
	Event string
	ID    string
	Data  string
}

// Stream is a live timeline connection. Call Next until io.EOF, then Close.
type Stream struct {
	resp   *http.Response
	reader *bufio.Reader
}

// FrameReader is the pull side of an event stream; the bridge consumes it.
type FrameReader interface {
	Next() (Frame, error)
	Close() error
}

// OpenStream opens the agent stream, resuming after lastSequence when non-zero.
func (c *Client) OpenStream(ctx context.Context, agentID string, lastSequence int64) (FrameReader, error) {
	stream, err := c.Stream(ctx, agentID, lastSequence)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

// Stream opens the agent timeline stream, resuming after lastSequence when non-zero.
func (c *Client) Stream(ctx context.Context, agentID string, lastSequence int64) (*Stream, error) {
	path := c.base + "/agents/" + url.PathEscape(agentID) + "/events/stream?stream_deltas=true"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("upstream: build stream request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "text/event-stream")
	if lastSequence > 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatInt(lastSequence, 10))
	}
	resp, err := c.streamer.Do(req)
	if err != nil {
		return nil, fmt.Errorf("upstream: open stream: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, decodeError(resp)
	}
	return &Stream{resp: resp, reader: bufio.NewReaderSize(resp.Body, 32*1024)}, nil
}

// Next returns the next frame. Heartbeat comments are skipped; io.EOF ends the stream.
func (s *Stream) Next() (Frame, error) {
	var frame Frame
	var data []string
	for {
		line, err := s.reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && (frame.Event == "" && len(data) == 0) {
				return Frame{}, io.EOF
			}
			if !errors.Is(err, io.EOF) {
				return Frame{}, fmt.Errorf("upstream: read stream: %w", err)
			}
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if frame.Event == "" && len(data) == 0 {
				if err != nil {
					return Frame{}, io.EOF
				}
				continue
			}
			frame.Data = strings.Join(data, "\n")
			return frame, nil
		case strings.HasPrefix(line, ":"):
			// heartbeat or comment
		case strings.HasPrefix(line, "event:"):
			frame.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "id:"):
			frame.ID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
		if err != nil {
			frame.Data = strings.Join(data, "\n")
			if frame.Event == "" {
				return Frame{}, io.EOF
			}
			return frame, nil
		}
	}
}

// Close releases the stream connection.
func (s *Stream) Close() error { return s.resp.Body.Close() }

func (c *Client) doJSON(ctx context.Context, method, path string, body any, headers map[string]string, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("upstream: encode body: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return fmt.Errorf("upstream: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("upstream: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return decodeError(resp)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("upstream: decode %s %s: %w", method, path, err)
	}
	return nil
}

func decodeError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	apiErr := &APIError{Status: resp.StatusCode}
	var payload struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &payload) == nil {
		apiErr.Code = payload.Code
		apiErr.Message = payload.Error
	}
	if apiErr.Message == "" {
		apiErr.Message = string(body)
	}
	return apiErr
}
