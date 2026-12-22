// Command relay runs the chat/agent bridge as a single long-lived process.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/link-seek/chat-relay/internal/bridge"
	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/config"
	"github.com/link-seek/chat-relay/internal/redact"
	"github.com/link-seek/chat-relay/internal/store"
	"github.com/link-seek/chat-relay/internal/upstream"
)

func main() {
	if err := run(); err != nil {
		slog.Error("relay stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := newLogger(cfg.LogLevel, cfg.ChatAppSecret, cfg.UpstreamAPIToken)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open state store: %w", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Warn("close state store", "error", err)
		}
	}()

	chatAPI, err := chat.NewAPI(chat.APIOptions{
		AppID:     cfg.ChatAppID,
		AppSecret: cfg.ChatAppSecret,
	})
	if err != nil {
		return fmt.Errorf("chat api: %w", err)
	}

	upstreamClient, err := upstream.New(upstream.Options{
		BaseURL:   cfg.UpstreamBaseURL,
		OrgID:     cfg.UpstreamOrgID,
		ProjectID: cfg.UpstreamProjectID,
		Token:     cfg.UpstreamAPIToken,
	})
	if err != nil {
		return fmt.Errorf("upstream client: %w", err)
	}

	// workers tracks running stream workers so a newly launched agent starts one
	// exactly once.
	workers := newWorkerPool(ctx, cfg.ReconcileInterval, logger)

	var profiles []bridge.ProfileOption
	for _, profile := range cfg.UpstreamProfiles {
		profiles = append(profiles, bridge.ProfileOption{Name: profile.Name, ID: profile.ID})
	}
	var schedules []bridge.Schedule
	for _, schedule := range cfg.Schedules {
		schedules = append(schedules, bridge.Schedule{
			Name: schedule.Name, ChatID: schedule.ChatID, ProfileID: schedule.ProfileID,
			Opening: schedule.Opening, Task: schedule.Task, Every: schedule.Every,
		})
	}

	relay, err := bridge.New(bridge.Options{
		Store:             st,
		Agents:            upstreamClient,
		Sender:            chatAPI,
		Files:             chatAPI,
		Threads:           chatAPI,
		Streamer:          upstreamClient,
		ProfileID:         cfg.UpstreamProfileID,
		Profiles:          profiles,
		TenantID:          cfg.UpstreamOrgID,
		OperatorIDs:       cfg.OperatorIDs,
		OnAgentRegistered: workers.startStream,
		Logger:            logger,
	})
	if err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	workers.attach(relay)

	handlers := chat.Handlers{
		OnMessage: func(ctx context.Context, event *larkim.P2MessageReceiveV1) error {
			raw, err := json.Marshal(event)
			if err != nil {
				return fmt.Errorf("encode message event: %w", err)
			}
			msg, err := chat.ParseMessageEvent(raw)
			if err != nil {
				logger.Warn("unsupported message", "error", err)
				return nil
			}
			return relay.HandleMessage(ctx, msg)
		},
		OnCard: func(ctx context.Context, event *larkcallback.CardActionTriggerEvent) (*larkcallback.CardActionTriggerResponse, error) {
			raw, err := json.Marshal(event)
			if err != nil {
				return nil, fmt.Errorf("encode card event: %w", err)
			}
			action, err := chat.ParseCardAction(raw)
			if err != nil {
				logger.Warn("unsupported card action", "error", err)
				return nil, nil
			}
			cardJSON, err := relay.HandleCardActionCard(ctx, action)
			if err != nil {
				if errors.Is(err, bridge.ErrNotOperator) {
					return &larkcallback.CardActionTriggerResponse{
						Toast: &larkcallback.Toast{Type: "warning", Content: "Only the configured operators can answer this."},
					}, nil
				}
				logger.Error("card action failed", "error", err)
				return &larkcallback.CardActionTriggerResponse{
					Toast: &larkcallback.Toast{Type: "warning", Content: "Could not update this interaction."},
				}, nil
			}
			response := &larkcallback.CardActionTriggerResponse{
				Toast: &larkcallback.Toast{Type: "success", Content: "Sent."},
			}
			if cardJSON != "" {
				response.Card = &larkcallback.Card{Type: "raw", Data: json.RawMessage(cardJSON)}
			}
			return response, nil
		},
	}

	connector := chat.NewConnector(cfg.ChatAppID, cfg.ChatAppSecret, handlers, logger)

	// Every conversation bound before this start needs a worker too.
	bindings, err := st.Bindings(ctx)
	if err != nil {
		return fmt.Errorf("list bindings: %w", err)
	}
	for _, agentID := range bindings {
		workers.startStream(agentID)
	}
	workers.reconcileOnce()
	logger.Info("relay ready",
		"db", cfg.DBPath,
		"agents", len(bindings),
		"operators", len(cfg.OperatorIDs),
		"reconcile_interval", cfg.ReconcileInterval.String(),
	)

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           probeHandler(st),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serverErr := make(chan error, 1)
	go func() {
		logger.Info("probe server listening", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	// The outbox drains queued agent output; it owns no external connection, so it
	// simply stops with the context.
	outboxDone := make(chan struct{})
	go func() {
		defer close(outboxDone)
		if err := relay.RunOutbox(ctx); err != nil && ctx.Err() == nil {
			logger.Error("outbox worker stopped", "error", err)
		}
	}()
	toolDone := make(chan struct{})
	go func() {
		defer close(toolDone)
		if err := relay.RunToolWorker(ctx); err != nil && ctx.Err() == nil {
			logger.Error("tool worker stopped", "error", err)
		}
	}()
	schedulerDone := make(chan struct{})
	go func() {
		defer close(schedulerDone)
		if err := relay.RunScheduler(ctx, schedules); err != nil && ctx.Err() == nil {
			logger.Error("scheduler stopped", "error", err)
		}
	}()

	connectorErr := make(chan error, 1)
	go func() {
		connectorErr <- connector.Start(ctx)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown requested")
	case err := <-serverErr:
		return fmt.Errorf("probe server: %w", err)
	case err := <-connectorErr:
		if err != nil {
			return fmt.Errorf("long connection: %w", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("shutdown probe server", "error", err)
	}
	if err := connector.Stop(shutdownCtx); err != nil {
		logger.Warn("stop long connection", "error", err)
	}
	workers.wait()
	<-outboxDone
	<-toolDone
	<-schedulerDone
	return nil
}

// workerPool owns one stream worker per agent plus the reconciliation sweep.
type workerPool struct {
	ctx       context.Context
	relay     *bridge.Bridge
	interval  time.Duration
	log       *slog.Logger
	reconcile func(context.Context, string) error
	mu        sync.Mutex
	running   map[string]struct{}
	wg        sync.WaitGroup
}

func newWorkerPool(ctx context.Context, interval time.Duration, log *slog.Logger) *workerPool {
	return &workerPool{ctx: ctx, interval: interval, log: log, running: make(map[string]struct{})}
}

// attach is called once the bridge exists (the pool needs it to run a worker).
func (p *workerPool) attach(relay *bridge.Bridge) *workerPool {
	p.relay = relay
	p.reconcile = relay.ReconcileInteractions
	go p.reconcileLoop()
	return p
}

// reconcileOnce sweeps every running agent right now. Called at startup so cards for
// interactions that opened while the process was down appear immediately.
func (p *workerPool) reconcileOnce() {
	p.mu.Lock()
	agents := make([]string, 0, len(p.running))
	for id := range p.running {
		agents = append(agents, id)
	}
	p.mu.Unlock()
	if p.reconcile == nil {
		return
	}
	for _, agentID := range agents {
		if err := p.reconcile(p.ctx, agentID); err != nil && p.ctx.Err() == nil {
			p.log.Warn("startup reconcile failed", "agent_id", agentID, "error", err)
		}
	}
}

// startStream launches a worker for an agent unless one already runs.
func (p *workerPool) startStream(agentID string) {
	p.mu.Lock()
	if _, exists := p.running[agentID]; exists {
		p.mu.Unlock()
		return
	}
	p.running[agentID] = struct{}{}
	p.mu.Unlock()

	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		defer func() {
			p.mu.Lock()
			delete(p.running, agentID)
			p.mu.Unlock()
		}()
		if err := p.relay.RunStream(p.ctx, agentID); err != nil && p.ctx.Err() == nil {
			p.log.Error("stream worker stopped", "agent_id", agentID, "error", err)
		}
	}()
}

// reconcileLoop periodically re-reads open interactions for every bound agent.
func (p *workerPool) reconcileLoop() {
	if p.interval <= 0 {
		return
	}
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-ticker.C:
			p.mu.Lock()
			agents := make([]string, 0, len(p.running))
			for id := range p.running {
				agents = append(agents, id)
			}
			p.mu.Unlock()
			for _, agentID := range agents {
				if err := p.relay.ReconcileInteractions(p.ctx, agentID); err != nil && p.ctx.Err() == nil {
					p.log.Warn("reconcile failed", "agent_id", agentID, "error", err)
				}
			}
		}
	}
}

func (p *workerPool) wait() { p.wg.Wait() }

// probeHandler exposes liveness and readiness only; everything else is 404.
func probeHandler(st *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := st.Ping(ctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("not ready\n"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready\n"))
	})
	return mux
}

func newLogger(level string, secrets ...string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	base := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})
	// Credentials must never reach the log, wherever they appear.
	return slog.New(redact.Wrap(base, redact.New(secrets...)))
}
