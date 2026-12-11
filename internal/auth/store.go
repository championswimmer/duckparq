package auth

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrNotFound indicates the requested user or session does not exist.
	ErrNotFound = errors.New("not found")
	// ErrAlreadyInitialized indicates the initial admin user already exists.
	ErrAlreadyInitialized = errors.New("admin already initialized")
	// ErrInvalidCredentials indicates an invalid password or expired/missing session.
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrSetupRequired indicates no admin user has been created yet.
	ErrSetupRequired = errors.New("admin setup required")
	// ErrWeakPassword indicates a password fails strength/length validation.
	ErrWeakPassword = errors.New("weak password")
	// ErrInvalidIngestKeyName indicates an ingest key name is empty or exceeds length limits.
	ErrInvalidIngestKeyName = errors.New("invalid ingest key name")
	// ErrInvalidAgentKeyName indicates an agent key name is empty or exceeds length limits.
	ErrInvalidAgentKeyName = errors.New("invalid agent key name")
)

// User represents an authenticated user account in the auth database.
// Currently duckparq operates with a single admin user, while preserving a
// multi-user-ready schema for future expansion.
type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	Role         string    `json:"role"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"-"`
	UpdatedAt    time.Time `json:"-"`
}

// Session represents a persisted browser login session keyed by a SHA-256 token hash.
type Session struct {
	ID        string
	UserID    string
	TokenHash string
	ExpiresAt time.Time
	CreatedAt time.Time
}

// IngestKey represents an API key for authenticating OTLP ingestion endpoints.
// Only the SHA-256 hash and a non-secret prefix are stored.
type IngestKey struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	KeyPrefix string     `json:"keyPrefix"`
	TokenHash string     `json:"-"`
	CreatedAt time.Time  `json:"createdAt"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

// AgentKey represents a read-only API key for AI agents (REST reads and the MCP endpoint).
// It shares its shape with IngestKey but lives in a separate table: an agent key never
// authenticates ingest and an ingest key never authenticates reads.
type AgentKey IngestKey

// Store abstracts persistence for users, sessions, ingest API keys, and agent API keys.
type Store interface {
	HasAnyUser(ctx context.Context) (bool, error)
	CreateInitialAdmin(ctx context.Context, user User) error
	GetUserByUsername(ctx context.Context, username string) (User, error)
	UpdateUserPassword(ctx context.Context, userID, passwordHash string, updatedAt time.Time) error
	CreateSession(ctx context.Context, sess Session) error
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (Session, User, error)
	DeleteSessionByTokenHash(ctx context.Context, tokenHash string) error
	DeleteUserSessions(ctx context.Context, userID string) error
	DeleteExpiredSessions(ctx context.Context, now time.Time) error
	CreateIngestKey(ctx context.Context, key IngestKey) error
	ListIngestKeys(ctx context.Context) ([]IngestKey, error)
	GetIngestKeyByTokenHash(ctx context.Context, tokenHash string) (IngestKey, error)
	RevokeIngestKey(ctx context.Context, id string, revokedAt time.Time) (IngestKey, error)
	CreateAgentKey(ctx context.Context, key AgentKey) error
	ListAgentKeys(ctx context.Context) ([]AgentKey, error)
	GetAgentKeyByTokenHash(ctx context.Context, tokenHash string) (AgentKey, error)
	RevokeAgentKey(ctx context.Context, id string, revokedAt time.Time) (AgentKey, error)
	Close() error
}
