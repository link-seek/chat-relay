// Package store persists relay state: which agent serves which conversation, which
// events were already handled, how far each stream was consumed, and what still has to
// be sent to the chat platform.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: keeps the binary static
)

// Store wraps a single-writer SQLite database.
type Store struct {
	db *sql.DB
}

// Outbox is one pending chat API call.
type Outbox struct {
	ID           int64
	Conversation string
	Payload      string
	Attempts     int
}

// Open opens (and creates) the database file and applies migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// SQLite tolerates exactly one writer; keeping the pool at one connection avoids
	// "database is locked" surprises under a burst of chat events.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	store := &Store{db: db}
	if err := store.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// Ping verifies the database still answers; readiness uses it.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

const schema = `
CREATE TABLE IF NOT EXISTS conversations (
  key               TEXT PRIMARY KEY,
  agent_id          TEXT NOT NULL,
  profile_id        TEXT NOT NULL,
  anchor_message_id TEXT NOT NULL DEFAULT '',
  created_at        INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS processed_events (
  event_id    TEXT PRIMARY KEY,
  agent_id    TEXT,
  created_at  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS interactions (
  id           TEXT PRIMARY KEY,
  agent_id     TEXT NOT NULL,
  conversation TEXT NOT NULL,
  message_id   TEXT NOT NULL DEFAULT '',
  kind         TEXT NOT NULL,
  state        TEXT NOT NULL,
  updated_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS cursors (
  agent_id      TEXT PRIMARY KEY,
  last_sequence INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS outbox (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  conversation TEXT NOT NULL,
  payload      TEXT NOT NULL,
  state        TEXT NOT NULL DEFAULT 'pending',
  attempts     INTEGER NOT NULL DEFAULT 0,
  next_at      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS artifact_deliveries (
  chat_id      TEXT NOT NULL,
  artifact_id  TEXT NOT NULL,
  created_at   INTEGER NOT NULL,
  PRIMARY KEY (chat_id, artifact_id)
);

CREATE TABLE IF NOT EXISTS schedule_state (
  name        TEXT PRIMARY KEY,
  last_run    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS bot_messages (
  conversation TEXT NOT NULL,
  message_id   TEXT NOT NULL,
  created_at   INTEGER NOT NULL,
  PRIMARY KEY (conversation, message_id)
);

CREATE TABLE IF NOT EXISTS pending_launches (
  conversation TEXT PRIMARY KEY,
  chat_id      TEXT NOT NULL,
  text         TEXT NOT NULL,
  actor_tenant TEXT NOT NULL,
  actor_user   TEXT NOT NULL,
  event_id     TEXT NOT NULL,
  message_id   TEXT NOT NULL DEFAULT '',
  attachments  TEXT NOT NULL DEFAULT '[]',
  expires_at   INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS outbox_due ON outbox (state, next_at);
CREATE INDEX IF NOT EXISTS interactions_open ON interactions (state, agent_id);
`

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	// Databases created before attachment-pending launches lack these columns.
	for _, column := range []struct {
		table string
		name  string
		ddl   string
	}{
		{"pending_launches", "message_id", "TEXT NOT NULL DEFAULT ''"},
		{"pending_launches", "attachments", "TEXT NOT NULL DEFAULT '[]'"},
		{"conversations", "anchor_message_id", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn(ctx, column.table, column.name, column.ddl); err != nil {
			return err
		}
	}
	return nil
}

// ensureColumn adds a column when it is not already present (SQLite has no
// ADD COLUMN IF NOT EXISTS).
func (s *Store) ensureColumn(ctx context.Context, table, column, ddl string) error {
	rows, err := s.db.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", table, err)
	}
	found := false
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan %s columns: %w", table, err)
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("inspect %s columns: %w", table, err)
	}
	_ = rows.Close()
	if found {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column+` `+ddl); err != nil {
		return fmt.Errorf("add %s.%s: %w", table, column, err)
	}
	return nil
}

// Bind records that a conversation is served by an agent.
func (s *Store) Bind(ctx context.Context, key, agentID, profileID string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO conversations (key, agent_id, profile_id, created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET agent_id = excluded.agent_id, profile_id = excluded.profile_id`,
		key, agentID, profileID, time.Now().UTC().Unix())
	if err != nil {
		return fmt.Errorf("bind conversation: %w", err)
	}
	return nil
}

// RecordBotMessage remembers a message id sent by the relay in a conversation.
func (s *Store) RecordBotMessage(ctx context.Context, conversation, messageID string) error {
	if conversation == "" || messageID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO bot_messages (conversation, message_id, created_at) VALUES (?, ?, ?)
		 ON CONFLICT(conversation, message_id) DO NOTHING`,
		conversation, messageID, time.Now().Unix())
	if err != nil {
		return fmt.Errorf("record bot message: %w", err)
	}
	return nil
}

// IsBotMessage reports whether messageID was sent by the relay in this conversation.
func (s *Store) IsBotMessage(ctx context.Context, conversation, messageID string) (bool, error) {
	if conversation == "" || messageID == "" {
		return false, nil
	}
	var exists int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM bot_messages WHERE conversation = ? AND message_id = ?`,
		conversation, messageID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read bot message: %w", err)
	}
	return true, nil
}

// SetAnchor stores the message id that bot output should reply to in a thread.
// It is a no-op when the conversation does not exist yet.
func (s *Store) SetAnchor(ctx context.Context, key, messageID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE conversations SET anchor_message_id = ? WHERE key = ?`, messageID, key)
	if err != nil {
		return fmt.Errorf("set conversation anchor: %w", err)
	}
	return nil
}

// Anchor returns the stored thread anchor message id, or "" when absent.
func (s *Store) Anchor(ctx context.Context, key string) (string, error) {
	var messageID string
	err := s.db.QueryRowContext(ctx,
		`SELECT anchor_message_id FROM conversations WHERE key = ?`, key).Scan(&messageID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read conversation anchor: %w", err)
	}
	return messageID, nil
}

// AgentFor returns the agent bound to a conversation key.
func (s *Store) AgentFor(ctx context.Context, key string) (string, bool, error) {
	var agentID string
	err := s.db.QueryRowContext(ctx, `SELECT agent_id FROM conversations WHERE key = ?`, key).Scan(&agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("lookup conversation: %w", err)
	}
	return agentID, true, nil
}

// Unbind removes a conversation binding so the next message starts a fresh agent.
func (s *Store) Unbind(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM conversations WHERE key = ?`, key)
	if err != nil {
		return fmt.Errorf("unbind conversation: %w", err)
	}
	return nil
}

// ConversationFor returns the conversation key served by an agent.
func (s *Store) ConversationFor(ctx context.Context, agentID string) (string, bool, error) {
	var key string
	err := s.db.QueryRowContext(ctx, `SELECT key FROM conversations WHERE agent_id = ? ORDER BY created_at DESC LIMIT 1`, agentID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("lookup agent conversation: %w", err)
	}
	return key, true, nil
}

// Bindings lists every conversation binding; stream workers and reconciliation start here.
func (s *Store) Bindings(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, agent_id FROM conversations`)
	if err != nil {
		return nil, fmt.Errorf("list bindings: %w", err)
	}
	defer rows.Close()

	out := make(map[string]string)
	for rows.Next() {
		var key, agentID string
		if err := rows.Scan(&key, &agentID); err != nil {
			return nil, fmt.Errorf("scan binding: %w", err)
		}
		out[key] = agentID
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bindings: %w", err)
	}
	return out, nil
}

// MarkEvent records a chat event and reports whether it is the first time we see it.
func (s *Store) MarkEvent(ctx context.Context, eventID, agentID string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO processed_events (event_id, agent_id, created_at) VALUES (?, ?, ?)`,
		eventID, agentID, time.Now().UTC().Unix())
	if err != nil {
		return false, fmt.Errorf("mark event: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("mark event rows: %w", err)
	}
	return affected == 1, nil
}

// Cursor returns the last consumed stream sequence, or 0 when the stream never started.
func (s *Store) Cursor(ctx context.Context, agentID string) (int64, error) {
	var seq int64
	err := s.db.QueryRowContext(ctx, `SELECT last_sequence FROM cursors WHERE agent_id = ?`, agentID).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read cursor: %w", err)
	}
	return seq, nil
}

// SetCursor stores the highest consumed sequence. Lower values are ignored so an
// out-of-order write can never rewind a stream.
func (s *Store) SetCursor(ctx context.Context, agentID string, seq int64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO cursors (agent_id, last_sequence) VALUES (?, ?)
		 ON CONFLICT(agent_id) DO UPDATE SET last_sequence = MAX(last_sequence, excluded.last_sequence)`,
		agentID, seq)
	if err != nil {
		return fmt.Errorf("set cursor: %w", err)
	}
	return nil
}

// ScheduleLastRun returns when a recurring schedule last completed successfully.
// ok is false when the schedule has never run on this relay.
func (s *Store) ScheduleLastRun(ctx context.Context, name string) (time.Time, bool, error) {
	var ts int64
	err := s.db.QueryRowContext(ctx, `SELECT last_run FROM schedule_state WHERE name = ?`, name).Scan(&ts)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read schedule state: %w", err)
	}
	return time.Unix(ts, 0).UTC(), true, nil
}

// RecordScheduleRun advances a schedule's persisted anchor. The next run is due
// at last_run + interval, so a process restart inside the interval does not
// create a duplicate thread.
func (s *Store) RecordScheduleRun(ctx context.Context, name string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO schedule_state (name, last_run) VALUES (?, ?)
		 ON CONFLICT(name) DO UPDATE SET last_run = excluded.last_run`,
		name, at.Unix())
	if err != nil {
		return fmt.Errorf("record schedule run: %w", err)
	}
	return nil
}

// Enqueue adds an outbound chat call to the outbox and returns its id.
func (s *Store) Enqueue(ctx context.Context, conversation, payload string) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO outbox (conversation, payload, next_at) VALUES (?, ?, 0)`,
		conversation, payload)
	if err != nil {
		return 0, fmt.Errorf("enqueue outbox: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("outbox id: %w", err)
	}
	return id, nil
}

// DueOutbox returns pending calls whose retry time has arrived, oldest first.
func (s *Store) DueOutbox(ctx context.Context, now time.Time, limit int) ([]Outbox, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, conversation, payload, attempts FROM outbox
		 WHERE state = 'pending' AND next_at <= ? ORDER BY id LIMIT ?`,
		now.UTC().Unix(), limit)
	if err != nil {
		return nil, fmt.Errorf("due outbox: %w", err)
	}
	defer rows.Close()

	var items []Outbox
	for rows.Next() {
		var item Outbox
		if err := rows.Scan(&item.ID, &item.Conversation, &item.Payload, &item.Attempts); err != nil {
			return nil, fmt.Errorf("scan outbox: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate outbox: %w", err)
	}
	return items, nil
}

// MarkSent removes a delivered call from the pending set.
func (s *Store) MarkSent(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE outbox SET state = 'sent' WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("mark outbox sent: %w", err)
	}
	return nil
}

// MarkRetry schedules another attempt and records it.
func (s *Store) MarkRetry(ctx context.Context, id int64, attempts int, nextAt time.Time, reason string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE outbox SET attempts = ?, next_at = ?, state = 'pending' WHERE id = ?`,
		attempts, nextAt.UTC().Unix(), id)
	if err != nil {
		return fmt.Errorf("mark outbox retry (%s): %w", reason, err)
	}
	return nil
}

// MarkFailed gives up on a call after permanent errors or the attempt budget.
func (s *Store) MarkFailed(ctx context.Context, id int64, attempts int, reason string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE outbox SET attempts = ?, state = 'failed' WHERE id = ?`,
		attempts, id)
	if err != nil {
		return fmt.Errorf("mark outbox failed (%s): %w", reason, err)
	}
	return nil
}

// InteractionRecord is one cached interaction and the card that presents it.
type InteractionRecord struct {
	ID           string
	AgentID      string
	Conversation string
	MessageID    string
	Kind         string
	State        string
}

// UpsertInteraction records an interaction and the chat message carrying its card.
func (s *Store) UpsertInteraction(ctx context.Context, rec InteractionRecord) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO interactions (id, agent_id, conversation, message_id, kind, state, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   message_id = excluded.message_id,
		   state = excluded.state,
		   updated_at = excluded.updated_at`,
		rec.ID, rec.AgentID, rec.Conversation, rec.MessageID, rec.Kind, rec.State, time.Now().UTC().Unix())
	if err != nil {
		return fmt.Errorf("upsert interaction: %w", err)
	}
	return nil
}

// Interaction returns one cached interaction.
func (s *Store) Interaction(ctx context.Context, id string) (InteractionRecord, bool, error) {
	var rec InteractionRecord
	err := s.db.QueryRowContext(ctx,
		`SELECT id, agent_id, conversation, message_id, kind, state FROM interactions WHERE id = ?`, id).
		Scan(&rec.ID, &rec.AgentID, &rec.Conversation, &rec.MessageID, &rec.Kind, &rec.State)
	if errors.Is(err, sql.ErrNoRows) {
		return InteractionRecord{}, false, nil
	}
	if err != nil {
		return InteractionRecord{}, false, fmt.Errorf("lookup interaction: %w", err)
	}
	return rec, true, nil
}

// SetInteractionState updates the cached state of an interaction.
func (s *Store) SetInteractionState(ctx context.Context, id, state string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE interactions SET state = ?, updated_at = ? WHERE id = ?`,
		state, time.Now().UTC().Unix(), id)
	if err != nil {
		return fmt.Errorf("update interaction state: %w", err)
	}
	return nil
}

// OpenInteractionsFor lists cached interactions that are still open for an agent.
func (s *Store) OpenInteractionsFor(ctx context.Context, agentID string) ([]InteractionRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, agent_id, conversation, message_id, kind, state FROM interactions
		 WHERE agent_id = ? AND state = 'open'`, agentID)
	if err != nil {
		return nil, fmt.Errorf("list open interactions: %w", err)
	}
	defer rows.Close()

	var out []InteractionRecord
	for rows.Next() {
		var rec InteractionRecord
		if err := rows.Scan(&rec.ID, &rec.AgentID, &rec.Conversation, &rec.MessageID, &rec.Kind, &rec.State); err != nil {
			return nil, fmt.Errorf("scan interaction: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// PendingLaunch is the first message of a conversation waiting for the user to pick a
// profile before an agent is launched.
type PendingLaunch struct {
	Conversation string
	ChatID       string
	Text         string
	ActorTenant  string
	ActorUser    string
	EventID      string
	MessageID    string
	Attachments  string // JSON array of chat attachments, fetched when the user chooses
	ExpiresAt    int64
}

// SavePendingLaunch stores (or replaces) the pending launch for a conversation.
func (s *Store) SavePendingLaunch(ctx context.Context, rec PendingLaunch) error {
	attachments := rec.Attachments
	if attachments == "" {
		attachments = "[]"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pending_launches (conversation, chat_id, text, actor_tenant, actor_user, event_id, message_id, attachments, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(conversation) DO UPDATE SET
		   chat_id = excluded.chat_id, text = excluded.text, actor_tenant = excluded.actor_tenant,
		   actor_user = excluded.actor_user, event_id = excluded.event_id, message_id = excluded.message_id,
		   attachments = excluded.attachments, expires_at = excluded.expires_at`,
		rec.Conversation, rec.ChatID, rec.Text, rec.ActorTenant, rec.ActorUser, rec.EventID, rec.MessageID, attachments, rec.ExpiresAt)
	if err != nil {
		return fmt.Errorf("save pending launch: %w", err)
	}
	return nil
}

// PendingLaunch returns the pending launch for a conversation, if any.
func (s *Store) PendingLaunch(ctx context.Context, conversation string) (PendingLaunch, bool, error) {
	var rec PendingLaunch
	err := s.db.QueryRowContext(ctx,
		`SELECT conversation, chat_id, text, actor_tenant, actor_user, event_id, message_id, attachments, expires_at
		 FROM pending_launches WHERE conversation = ?`, conversation).
		Scan(&rec.Conversation, &rec.ChatID, &rec.Text, &rec.ActorTenant, &rec.ActorUser, &rec.EventID, &rec.MessageID, &rec.Attachments, &rec.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return PendingLaunch{}, false, nil
	}
	if err != nil {
		return PendingLaunch{}, false, fmt.Errorf("lookup pending launch: %w", err)
	}
	return rec, true, nil
}

// DeletePendingLaunch removes the pending launch for a conversation.
func (s *Store) DeletePendingLaunch(ctx context.Context, conversation string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM pending_launches WHERE conversation = ?`, conversation); err != nil {
		return fmt.Errorf("delete pending launch: %w", err)
	}
	return nil
}

// ClaimArtifact reserves one artifact delivery per chat. It returns true only for the
// first claim; concurrent stream/tool paths then cannot send the same file twice.
func (s *Store) ClaimArtifact(ctx context.Context, chatID, artifactID string) (bool, error) {
	if chatID == "" || artifactID == "" {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO artifact_deliveries (chat_id, artifact_id, created_at) VALUES (?, ?, ?)`,
		chatID, artifactID, time.Now().UTC().Unix())
	if err != nil {
		return false, fmt.Errorf("claim artifact: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim artifact rows: %w", err)
	}
	return rows == 1, nil
}

// ReleaseArtifact clears a claim whose delivery failed, so a later event may retry.
func (s *Store) ReleaseArtifact(ctx context.Context, chatID, artifactID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM artifact_deliveries WHERE chat_id = ? AND artifact_id = ?`, chatID, artifactID)
	if err != nil {
		return fmt.Errorf("release artifact: %w", err)
	}
	return nil
}
