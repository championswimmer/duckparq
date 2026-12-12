package auth

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/diagnostics"
	"modernc.org/sqlite"
)

// SQLiteStore persists users and sessions in an embedded pure-Go SQLite database.
type SQLiteStore struct {
	db *sql.DB
}

const (
	// BenchmarkSQLiteMixedMetadata showed that wider pools can improve aggregate
	// throughput, but also raise read/write tail latency and pool waits. Keep the
	// conservative one-connection default until those trade-offs change.
	defaultSQLiteMaxOpenConns = 1
	sqliteBusyTimeoutMS       = 5000
)

// DB returns the shared connection pool for other application metadata tables.
func (s *SQLiteStore) DB() *sql.DB { return s.db }

// PoolStats returns cumulative database/sql counters for the shared metadata
// pool without exposing any query text or customer identifiers.
func (s *SQLiteStore) PoolStats() diagnostics.PoolSnapshot {
	return diagnostics.SnapshotPool(s.db.Stats())
}

// NewSQLiteStore opens (or creates) the SQLite auth database at dbPath and
// ensures the schema is initialized.
func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	dsn, inMemory, dbDir, err := configureSQLiteDSN(dbPath)
	if err != nil {
		return nil, err
	}
	if dbDir != "" {
		if err := os.MkdirAll(dbDir, 0o700); err != nil {
			return nil, fmt.Errorf("create auth db directory: %w", err)
		}
	}

	connector, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite auth db: %w", err)
	}
	db := sql.OpenDB(verifyingSQLiteConnector{Connector: connector, wal: !inMemory})
	// In-memory databases require one connection to retain their private schema.
	// File-backed databases keep this conservative default unless the mixed
	// metadata benchmark demonstrates a reliable benefit from more readers.
	db.SetMaxOpenConns(defaultSQLiteMaxOpenConns)
	db.SetMaxIdleConns(defaultSQLiteMaxOpenConns)

	if err := configureSQLite(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &SQLiteStore{db: db}, nil
}

func configureSQLite(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS users (
  id TEXT PRIMARY KEY,
  username TEXT NOT NULL UNIQUE,
  role TEXT NOT NULL DEFAULT 'admin',
  password_hash TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL,
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions(expires_at);
CREATE TABLE IF NOT EXISTS ingest_keys (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  key_prefix TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL,
  revoked_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_ingest_keys_created_at ON ingest_keys(created_at);
CREATE TABLE IF NOT EXISTS agent_keys (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  key_prefix TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL,
  revoked_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_agent_keys_created_at ON agent_keys(created_at);
`
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("initialize auth schema: %w", err)
	}
	return nil
}

var reservedSQLiteDSNKeys = [...]string{
	"_foreign_keys", "_fk",
	"_busy_timeout", "_timeout",
	"_journal_mode", "_journal",
}

func configureSQLiteDSN(input string) (dsn string, inMemory bool, dir string, err error) {
	name, rawQuery, _ := strings.Cut(input, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", false, "", fmt.Errorf("parse sqlite DSN query: %w", err)
	}
	for _, key := range reservedSQLiteDSNKeys {
		if _, exists := query[key]; exists {
			return "", false, "", fmt.Errorf("sqlite DSN parameter %q is reserved", key)
		}
	}
	for _, pragma := range query["_pragma"] {
		normalized := strings.ToLower(pragma)
		for _, reserved := range []string{"foreign_keys", "busy_timeout", "journal_mode"} {
			if strings.Contains(normalized, reserved) {
				return "", false, "", fmt.Errorf("sqlite DSN PRAGMA %q is reserved", pragma)
			}
		}
	}

	fileURI := strings.HasPrefix(name, "file:")
	inMemory = name == ":memory:"
	if fileURI {
		path, pathErr := sqliteURIPath(name)
		if pathErr != nil {
			return "", false, "", pathErr
		}
		inMemory = path == ":memory:" || strings.EqualFold(query.Get("mode"), "memory")
	}
	// SQLite URI parameters only affect file: names. A plain filename with
	// mode=memory is therefore a normal on-disk database.

	query.Set("_foreign_keys", "1")
	query.Set("_busy_timeout", fmt.Sprint(sqliteBusyTimeoutMS))
	if !inMemory {
		query.Set("_journal_mode", "WAL")
	}
	dsn = name
	if encoded := query.Encode(); encoded != "" {
		dsn += "?" + encoded
	}

	switch {
	case inMemory, name == "", name == ":memory:":
		return dsn, inMemory, "", nil
	case fileURI:
		path, err := sqliteURIPath(name)
		if err != nil {
			return "", false, "", err
		}
		return dsn, false, filepath.Dir(path), nil
	default:
		return dsn, false, filepath.Dir(name), nil
	}
}

func sqliteURIPath(uri string) (string, error) {
	opaque := strings.TrimPrefix(uri, "file:")
	if strings.HasPrefix(opaque, "//") {
		parsed, err := url.Parse(uri)
		if err != nil {
			return "", fmt.Errorf("parse sqlite file URI %q: %w", uri, err)
		}
		if parsed.Host != "" && parsed.Host != "localhost" {
			return "", fmt.Errorf("sqlite file URI %q has unsupported host %q", uri, parsed.Host)
		}
		return url.PathUnescape(parsed.EscapedPath())
	}
	return url.PathUnescape(opaque)
}

type verifyingSQLiteConnector struct {
	driver.Connector
	wal bool
}

func (c verifyingSQLiteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	query, ok := conn.(sqlite.ExecQuerierContext)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("sqlite connection does not expose context query support")
	}
	checks := map[string]any{
		"foreign_keys": int64(1),
		"busy_timeout": int64(sqliteBusyTimeoutMS),
	}
	if c.wal {
		checks["journal_mode"] = "wal"
	}
	for pragma, want := range checks {
		got, err := sqlitePragmaValue(ctx, query, pragma)
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("verify sqlite %s: %w", pragma, err)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			_ = conn.Close()
			return nil, fmt.Errorf("verify sqlite %s: got %v, want %v", pragma, got, want)
		}
	}
	return conn, nil
}

func sqlitePragmaValue(ctx context.Context, conn sqlite.ExecQuerierContext, name string) (driver.Value, error) {
	rows, err := conn.QueryContext(ctx, "PRAGMA "+name, nil)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	dest := make([]driver.Value, len(rows.Columns()))
	if err := rows.Next(dest); err != nil {
		return nil, err
	}
	if len(dest) != 1 {
		return nil, fmt.Errorf("%d result columns", len(dest))
	}
	value := dest[0]
	switch stringValue := value.(type) {
	case string:
		if name == "journal_mode" {
			return strings.ToLower(stringValue), nil
		}
	}
	return value, nil
}

func (s *SQLiteStore) HasAnyUser(ctx context.Context) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *SQLiteStore) CreateInitialAdmin(ctx context.Context, user User) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return ErrAlreadyInitialized
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO users (id, username, role, password_hash, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		user.ID,
		user.Username,
		user.Role,
		user.PasswordHash,
		formatTimestamp(user.CreatedAt),
		formatTimestamp(user.UpdatedAt),
	)
	if err != nil {
		return err
	}

	return tx.Commit()
}

func (s *SQLiteStore) GetUserByUsername(ctx context.Context, username string) (User, error) {
	var u User
	var createdStr, updatedStr string
	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, username, role, password_hash, created_at, updated_at FROM users WHERE username = ?`,
		username,
	).Scan(&u.ID, &u.Username, &u.Role, &u.PasswordHash, &createdStr, &updatedStr)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}

	if u.CreatedAt, err = parseTimestamp(createdStr); err != nil {
		return User{}, err
	}
	if u.UpdatedAt, err = parseTimestamp(updatedStr); err != nil {
		return User{}, err
	}
	return u, nil
}

func (s *SQLiteStore) UpdateUserPassword(ctx context.Context, userID, passwordHash string, updatedAt time.Time) error {
	res, err := s.db.ExecContext(
		ctx,
		`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		passwordHash,
		formatTimestamp(updatedAt),
		userID,
	)
	if err != nil {
		return err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) CreateSession(ctx context.Context, sess Session) error {
	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO sessions (id, user_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		sess.ID,
		sess.UserID,
		sess.TokenHash,
		formatTimestamp(sess.ExpiresAt),
		formatTimestamp(sess.CreatedAt),
	)
	return err
}

func (s *SQLiteStore) GetSessionByTokenHash(ctx context.Context, tokenHash string) (Session, User, error) {
	var sess Session
	var u User
	var sessExpStr, sessCreatedStr, userCreatedStr, userUpdatedStr string

	err := s.db.QueryRowContext(
		ctx,
		`SELECT s.id, s.user_id, s.token_hash, s.expires_at, s.created_at,
		        u.id, u.username, u.role, u.password_hash, u.created_at, u.updated_at
		 FROM sessions s
		 JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = ?`,
		tokenHash,
	).Scan(
		&sess.ID, &sess.UserID, &sess.TokenHash, &sessExpStr, &sessCreatedStr,
		&u.ID, &u.Username, &u.Role, &u.PasswordHash, &userCreatedStr, &userUpdatedStr,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Session{}, User{}, ErrNotFound
		}
		return Session{}, User{}, err
	}

	if sess.ExpiresAt, err = parseTimestamp(sessExpStr); err != nil {
		return Session{}, User{}, err
	}
	if sess.CreatedAt, err = parseTimestamp(sessCreatedStr); err != nil {
		return Session{}, User{}, err
	}
	if u.CreatedAt, err = parseTimestamp(userCreatedStr); err != nil {
		return Session{}, User{}, err
	}
	if u.UpdatedAt, err = parseTimestamp(userUpdatedStr); err != nil {
		return Session{}, User{}, err
	}
	return sess, u, nil
}

func (s *SQLiteStore) DeleteSessionByTokenHash(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (s *SQLiteStore) DeleteUserSessions(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

func (s *SQLiteStore) DeleteExpiredSessions(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, formatTimestamp(now))
	return err
}

func (s *SQLiteStore) CreateIngestKey(ctx context.Context, key IngestKey) error {
	return s.insertKey(ctx, "ingest_keys", key)
}

func (s *SQLiteStore) ListIngestKeys(ctx context.Context) ([]IngestKey, error) {
	return s.listKeys(ctx, "ingest_keys")
}

func (s *SQLiteStore) GetIngestKeyByTokenHash(ctx context.Context, tokenHash string) (IngestKey, error) {
	return s.getKeyByTokenHash(ctx, "ingest_keys", tokenHash)
}

func (s *SQLiteStore) RevokeIngestKey(ctx context.Context, id string, revokedAt time.Time) (IngestKey, error) {
	return s.revokeKey(ctx, "ingest_keys", id, revokedAt)
}

func (s *SQLiteStore) CreateAgentKey(ctx context.Context, key AgentKey) error {
	return s.insertKey(ctx, "agent_keys", IngestKey(key))
}

func (s *SQLiteStore) ListAgentKeys(ctx context.Context) ([]AgentKey, error) {
	keys, err := s.listKeys(ctx, "agent_keys")
	if err != nil {
		return nil, err
	}
	out := make([]AgentKey, len(keys))
	for i, k := range keys {
		out[i] = AgentKey(k)
	}
	return out, nil
}

func (s *SQLiteStore) GetAgentKeyByTokenHash(ctx context.Context, tokenHash string) (AgentKey, error) {
	k, err := s.getKeyByTokenHash(ctx, "agent_keys", tokenHash)
	return AgentKey(k), err
}

func (s *SQLiteStore) RevokeAgentKey(ctx context.Context, id string, revokedAt time.Time) (AgentKey, error) {
	k, err := s.revokeKey(ctx, "agent_keys", id, revokedAt)
	return AgentKey(k), err
}

// The helpers below back both ingest_keys and agent_keys, which have identical
// schemas. table is always a package-internal constant, never user input.

func (s *SQLiteStore) insertKey(ctx context.Context, table string, key IngestKey) error {
	var revokedAt sql.NullString
	if key.RevokedAt != nil {
		revokedAt = sql.NullString{String: formatTimestamp(*key.RevokedAt), Valid: true}
	}
	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO `+table+` (id, name, key_prefix, token_hash, created_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
		key.ID,
		key.Name,
		key.KeyPrefix,
		key.TokenHash,
		formatTimestamp(key.CreatedAt),
		revokedAt,
	)
	return err
}

func (s *SQLiteStore) listKeys(ctx context.Context, table string) ([]IngestKey, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, name, key_prefix, token_hash, created_at, revoked_at
		 FROM `+table+`
		 ORDER BY created_at DESC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	keys := make([]IngestKey, 0)
	for rows.Next() {
		k, err := scanIngestKey(rows)
		if err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return keys, nil
}

func (s *SQLiteStore) getKeyByTokenHash(ctx context.Context, table, tokenHash string) (IngestKey, error) {
	row := s.db.QueryRowContext(
		ctx,
		`SELECT id, name, key_prefix, token_hash, created_at, revoked_at
		 FROM `+table+`
		 WHERE token_hash = ?`,
		tokenHash,
	)
	k, err := scanIngestKey(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return IngestKey{}, ErrNotFound
		}
		return IngestKey{}, err
	}
	return k, nil
}

func (s *SQLiteStore) revokeKey(ctx context.Context, table, id string, revokedAt time.Time) (IngestKey, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IngestKey{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE `+table+` SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		formatTimestamp(revokedAt),
		id,
	); err != nil {
		return IngestKey{}, err
	}

	row := tx.QueryRowContext(
		ctx,
		`SELECT id, name, key_prefix, token_hash, created_at, revoked_at
		 FROM `+table+`
		 WHERE id = ?`,
		id,
	)
	k, err := scanIngestKey(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return IngestKey{}, ErrNotFound
		}
		return IngestKey{}, err
	}
	if err := tx.Commit(); err != nil {
		return IngestKey{}, err
	}
	return k, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanIngestKey(s rowScanner) (IngestKey, error) {
	var k IngestKey
	var createdStr string
	var revokedStr sql.NullString
	if err := s.Scan(&k.ID, &k.Name, &k.KeyPrefix, &k.TokenHash, &createdStr, &revokedStr); err != nil {
		return IngestKey{}, err
	}
	var err error
	if k.CreatedAt, err = parseTimestamp(createdStr); err != nil {
		return IngestKey{}, err
	}
	if revokedStr.Valid {
		t, err := parseTimestamp(revokedStr.String)
		if err != nil {
			return IngestKey{}, err
		}
		k.RevokedAt = &t
	}
	return k, nil
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

func formatTimestamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTimestamp(s string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, s)
}
