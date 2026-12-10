package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// SQLiteStore persists users and sessions in an embedded pure-Go SQLite database.
type SQLiteStore struct {
	db *sql.DB
}

// DB returns the shared connection pool for other application metadata tables.
func (s *SQLiteStore) DB() *sql.DB { return s.db }

// NewSQLiteStore opens (or creates) the SQLite auth database at dbPath and
// ensures the schema is initialized.
func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	inMemory := dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:")
	if !inMemory {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			return nil, fmt.Errorf("create auth db directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite auth db: %w", err)
	}
	// Keep a single connection so :memory: shares state and file-backed DBs avoid SQLITE_BUSY.
	db.SetMaxOpenConns(1)

	if err := configureSQLite(db, !inMemory); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &SQLiteStore{db: db}, nil
}

func configureSQLite(db *sql.DB, enableWAL bool) error {
	pragmas := []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
	}
	if enableWAL {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL;")
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			return fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}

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
`
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("initialize auth schema: %w", err)
	}
	return nil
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
	var revokedAt sql.NullString
	if key.RevokedAt != nil {
		revokedAt = sql.NullString{String: formatTimestamp(*key.RevokedAt), Valid: true}
	}
	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO ingest_keys (id, name, key_prefix, token_hash, created_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
		key.ID,
		key.Name,
		key.KeyPrefix,
		key.TokenHash,
		formatTimestamp(key.CreatedAt),
		revokedAt,
	)
	return err
}

func (s *SQLiteStore) ListIngestKeys(ctx context.Context) ([]IngestKey, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, name, key_prefix, token_hash, created_at, revoked_at
		 FROM ingest_keys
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

func (s *SQLiteStore) GetIngestKeyByTokenHash(ctx context.Context, tokenHash string) (IngestKey, error) {
	row := s.db.QueryRowContext(
		ctx,
		`SELECT id, name, key_prefix, token_hash, created_at, revoked_at
		 FROM ingest_keys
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

func (s *SQLiteStore) RevokeIngestKey(ctx context.Context, id string, revokedAt time.Time) (IngestKey, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IngestKey{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE ingest_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		formatTimestamp(revokedAt),
		id,
	); err != nil {
		return IngestKey{}, err
	}

	row := tx.QueryRowContext(
		ctx,
		`SELECT id, name, key_prefix, token_hash, created_at, revoked_at
		 FROM ingest_keys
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

func (s *SQLiteStore) HasAnyIngestKey(ctx context.Context) (bool, error) {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ingest_keys)`).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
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
