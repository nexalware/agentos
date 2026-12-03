// Package memory keeps each agent's conversation history per thread, in the store the owner chooses.
package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"github.com/nexalware/agentos/engine/internal/modules/models"
)

// Store kinds.
const (
	StoreSQLite   = "sqlite"
	StorePostgres = "postgres"
	StoreNone     = "none"
)

// loadLimit is how many of a thread's newest messages are read for one run.
const loadLimit = 2_000

// imageNote stands in for an image, which memory does not keep.
const imageNote = "[An image was shared here; images are not kept in memory.]"

// Store saves and loads thread histories in a SQL database.
//
// Fields:
//
//	keep: The newest messages kept per thread; older ones are deleted when new ones are saved.
type Store struct {
	db       *sql.DB
	postgres bool
	keep     int
}

// record is one message as stored: text only, never image bytes.
//
// Fields:
//
//	Calls: The assistant's tool calls.
//	CallID: For a tool result, the call it answers.
type record struct {
	Role    models.Role `json:"role"`
	Text    string      `json:"text,omitempty"`
	Calls   []call      `json:"calls,omitempty"`
	CallID  string      `json:"call_id,omitempty"`
	IsError bool        `json:"is_error,omitempty"`
}

// call is one stored tool call.
type call struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

const schema = `CREATE TABLE IF NOT EXISTS agentos_memory (
	agent TEXT NOT NULL,
	thread TEXT NOT NULL,
	seq BIGINT NOT NULL,
	message TEXT NOT NULL,
	created_ms BIGINT NOT NULL,
	PRIMARY KEY (agent, thread, seq)
)`

// openSQLite opens or creates a SQLite file that only the engine's user can read.
func openSQLite(ctx context.Context, path string, keep int) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("memory: create the folder for %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("memory: open %s: %w", path, err)
	}
	f.Close()
	dsn := "file:" + path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("memory: open %s: %w", path, err)
	}
	return prepare(ctx, db, false, keep)
}

// openPostgres connects to Postgres; the address comes from .env, never nexalware.toml.
func openPostgres(ctx context.Context, url string, keep int) (*Store, error) {
	db, err := sql.Open("pgx", url)
	if err != nil {
		return nil, errors.New("memory: the Postgres address is not valid")
	}
	db.SetMaxOpenConns(16)
	return prepare(ctx, db, true, keep)
}

// prepare checks the connection and creates the table when it is missing.
func prepare(ctx context.Context, db *sql.DB, postgres bool, keep int) (*Store, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("memory: prepare the store: %w", err)
	}
	return &Store{db: db, postgres: postgres, keep: keep}, nil
}

// Close releases the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// query rewrites ? placeholders as $1, $2, ... for Postgres.
func (s *Store) query(q string) string {
	if !s.postgres {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Load returns a thread's newest messages, oldest first, starting at a message from the user.
func (s *Store) Load(ctx context.Context, agent, thread string) ([]models.Message, error) {
	rows, err := s.db.QueryContext(ctx, s.query(
		`SELECT message FROM agentos_memory WHERE agent = ? AND thread = ? ORDER BY seq DESC LIMIT ?`),
		agent, thread, loadLimit)
	if err != nil {
		return nil, fmt.Errorf("memory: load: %w", err)
	}
	defer rows.Close()
	var newestFirst []models.Message
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("memory: load: %w", err)
		}
		var rec record
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return nil, fmt.Errorf("memory: a stored message cannot be read: %w", err)
		}
		newestFirst = append(newestFirst, rec.message())
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("memory: load: %w", err)
	}
	history := make([]models.Message, 0, len(newestFirst))
	for i := len(newestFirst) - 1; i >= 0; i-- {
		history = append(history, newestFirst[i])
	}
	return fromFirstUserMessage(history), nil
}

// Append saves a run's new messages after the thread's existing ones and deletes the oldest beyond keep.
func (s *Store) Append(ctx context.Context, agent, thread string, messages []models.Message) error {
	if len(messages) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("memory: save: %w", err)
	}
	defer tx.Rollback()
	if s.postgres {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || '/' || $2, 0))`, agent, thread); err != nil {
			return fmt.Errorf("memory: save: %w", err)
		}
	}
	var last int64
	if err := tx.QueryRowContext(ctx, s.query(
		`SELECT COALESCE(MAX(seq), 0) FROM agentos_memory WHERE agent = ? AND thread = ?`), agent, thread).Scan(&last); err != nil {
		return fmt.Errorf("memory: save: %w", err)
	}
	now := time.Now().UnixMilli()
	insert := s.query(`INSERT INTO agentos_memory (agent, thread, seq, message, created_ms) VALUES (?, ?, ?, ?, ?)`)
	for i, m := range messages {
		raw, err := json.Marshal(recordOf(m))
		if err != nil {
			return fmt.Errorf("memory: save: %w", err)
		}
		if _, err := tx.ExecContext(ctx, insert, agent, thread, last+int64(i)+1, string(raw), now); err != nil {
			return fmt.Errorf("memory: save: %w", err)
		}
	}
	newest := last + int64(len(messages))
	if _, err := tx.ExecContext(ctx, s.query(
		`DELETE FROM agentos_memory WHERE agent = ? AND thread = ? AND seq <= ?`), agent, thread, newest-int64(s.keep)); err != nil {
		return fmt.Errorf("memory: save: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("memory: save: %w", err)
	}
	return nil
}

// Forget deletes a thread's history for one agent, or for every agent when agent is empty.
func (s *Store) Forget(ctx context.Context, agent, thread string) (int64, error) {
	q, args := `DELETE FROM agentos_memory WHERE thread = ?`, []any{thread}
	if agent != "" {
		q, args = q+` AND agent = ?`, append(args, agent)
	}
	res, err := s.db.ExecContext(ctx, s.query(q), args...)
	if err != nil {
		return 0, fmt.Errorf("memory: forget: %w", err)
	}
	return res.RowsAffected()
}

// recordOf converts a message for storage; images become a short note.
func recordOf(m models.Message) record {
	rec := record{Role: m.Role, CallID: m.ToolCallID, IsError: m.IsError}
	texts := make([]string, 0, len(m.Parts))
	for _, p := range m.Parts {
		if p.Image != nil {
			texts = append(texts, imageNote)
			continue
		}
		texts = append(texts, p.Text)
	}
	rec.Text = strings.Join(texts, "\n\n")
	for _, c := range m.ToolCalls {
		rec.Calls = append(rec.Calls, call{ID: c.ID, Name: c.Name, Arguments: c.Arguments})
	}
	return rec
}

// message converts a stored record back.
func (r record) message() models.Message {
	m := models.Message{Role: r.Role, Parts: []models.Part{{Text: r.Text}}, ToolCallID: r.CallID, IsError: r.IsError}
	for _, c := range r.Calls {
		m.ToolCalls = append(m.ToolCalls, models.ToolCall{ID: c.ID, Name: c.Name, Arguments: c.Arguments})
	}
	return m
}

// fromFirstUserMessage drops messages before the first user message, so a turn is never cut in half.
func fromFirstUserMessage(history []models.Message) []models.Message {
	for i, m := range history {
		if m.Role == models.RoleUser {
			return history[i:]
		}
	}
	return nil
}

// Fit drops the oldest whole turns until the history is at most budget tokens, estimated from its size.
func Fit(history []models.Message, budget int64) []models.Message {
	sizes := make([]int64, len(history))
	var total int64
	for i, m := range history {
		sizes[i] = tokens(m)
		total += sizes[i]
	}
	start := 0
	for total > budget && start < len(history) {
		total -= sizes[start]
		start++
		for start < len(history) && history[start].Role != models.RoleUser {
			total -= sizes[start]
			start++
		}
	}
	return history[start:]
}

// tokens estimates a message's size in tokens, as the router does.
func tokens(m models.Message) int64 {
	chars := len(m.Text())
	for _, c := range m.ToolCalls {
		chars += len(c.Name) + len(c.Arguments)
	}
	return int64(chars)/3 + 4
}
