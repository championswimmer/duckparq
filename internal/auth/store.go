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

// Store abstracts persistence for users and sessions.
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
	Close() error
}
