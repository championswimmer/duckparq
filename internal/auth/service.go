package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	// AdminUsername is the fixed single-admin username until multi-user support is added.
	AdminUsername = "admin"
	// AdminRole is the role assigned to the single admin user.
	AdminRole = "admin"

	defaultSessionTTL = 7 * 24 * time.Hour

	ingestKeyTokenPrefix      = "dpq_"
	ingestKeyDisplayPrefixLen = 12
	maxIngestKeyNameLen       = 128

	agentKeyTokenPrefix      = "dpqa_"
	agentKeyDisplayPrefixLen = 12
	maxAgentKeyNameLen       = 128
)

// Service coordinates single-admin onboarding, env-var bootstrapping, login, sessions,
// and OTLP ingest API key management.
type Service struct {
	store             Store
	sessionTTL        time.Duration
	mu                sync.RWMutex
	envPasswordActive bool
	now               func() time.Time
}

// NewService constructs an auth Service backed by store.
func NewService(store Store, sessionTTL time.Duration) *Service {
	if sessionTTL <= 0 {
		sessionTTL = defaultSessionTTL
	}
	return &Service{
		store:      store,
		sessionTTL: sessionTTL,
		now:        func() time.Time { return time.Now().UTC() },
	}
}

// SetSessionTTL changes the lifetime of sessions created from now on.
// Existing sessions keep their expiry. Non-positive values are ignored.
func (s *Service) SetSessionTTL(ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	s.mu.Lock()
	s.sessionTTL = ttl
	s.mu.Unlock()
}

// BootstrapFromEnv optionally initializes or synchronizes the admin password from
// an environment variable (e.g. DUCKPARQ_ADMIN_PASSWORD). When envPassword is empty,
// no changes are made so Trust-on-First-Use or existing DB credentials remain intact.
func (s *Service) BootstrapFromEnv(ctx context.Context, envPassword string) (bool, error) {
	if strings.TrimSpace(envPassword) == "" {
		return false, nil
	}

	s.mu.Lock()
	s.envPasswordActive = true
	s.mu.Unlock()

	existing, err := s.store.GetUserByUsername(ctx, AdminUsername)
	if errors.Is(err, ErrNotFound) {
		hash, err := HashPassword(envPassword)
		if err != nil {
			return false, fmt.Errorf("hash env admin password: %w", err)
		}
		id, err := randomHexID(16)
		if err != nil {
			return false, err
		}
		now := s.now()
		err = s.store.CreateInitialAdmin(ctx, User{
			ID:           id,
			Username:     AdminUsername,
			Role:         AdminRole,
			PasswordHash: hash,
			CreatedAt:    now,
			UpdatedAt:    now,
		})
		if err != nil {
			return false, fmt.Errorf("create env admin user: %w", err)
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("lookup admin user: %w", err)
	}

	// Only re-hash and revoke sessions if the env password actually changed.
	match, err := VerifyPassword(envPassword, existing.PasswordHash)
	if err == nil && match {
		return true, nil
	}

	hash, err := HashPassword(envPassword)
	if err != nil {
		return false, fmt.Errorf("hash updated env admin password: %w", err)
	}
	if err := s.store.UpdateUserPassword(ctx, existing.ID, hash, s.now()); err != nil {
		return false, fmt.Errorf("update env admin password: %w", err)
	}
	if err := s.store.DeleteUserSessions(ctx, existing.ID); err != nil {
		return false, fmt.Errorf("invalidate old sessions after password change: %w", err)
	}
	return true, nil
}

// EnvPasswordActive reports whether the server was started with DUCKPARQ_ADMIN_PASSWORD set.
func (s *Service) EnvPasswordActive() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.envPasswordActive
}

// IsInitialized returns true once the initial admin user exists in the database.
func (s *Service) IsInitialized(ctx context.Context) (bool, error) {
	return s.store.HasAnyUser(ctx)
}

// SetupInitialAdmin performs Trust-on-First-Use admin creation and opens an authenticated session.
func (s *Service) SetupInitialAdmin(ctx context.Context, password string) (User, string, time.Time, error) {
	if err := ValidatePassword(password); err != nil {
		return User{}, "", time.Time{}, err
	}

	hash, err := HashPassword(password)
	if err != nil {
		return User{}, "", time.Time{}, fmt.Errorf("hash password: %w", err)
	}
	id, err := randomHexID(16)
	if err != nil {
		return User{}, "", time.Time{}, err
	}

	now := s.now()
	user := User{
		ID:           id,
		Username:     AdminUsername,
		Role:         AdminRole,
		PasswordHash: hash,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.CreateInitialAdmin(ctx, user); err != nil {
		return User{}, "", time.Time{}, err
	}

	rawToken, expiresAt, err := s.issueSession(ctx, user.ID, now)
	if err != nil {
		return User{}, "", time.Time{}, err
	}
	return user, rawToken, expiresAt, nil
}

// Login verifies the admin password and issues a new session token.
func (s *Service) Login(ctx context.Context, password string) (User, string, time.Time, error) {
	initialized, err := s.store.HasAnyUser(ctx)
	if err != nil {
		return User{}, "", time.Time{}, err
	}
	if !initialized {
		return User{}, "", time.Time{}, ErrSetupRequired
	}

	user, err := s.store.GetUserByUsername(ctx, AdminUsername)
	if errors.Is(err, ErrNotFound) {
		return User{}, "", time.Time{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, "", time.Time{}, err
	}

	match, err := VerifyPassword(password, user.PasswordHash)
	if err != nil || !match {
		return User{}, "", time.Time{}, ErrInvalidCredentials
	}

	now := s.now()
	_ = s.store.DeleteExpiredSessions(ctx, now)

	rawToken, expiresAt, err := s.issueSession(ctx, user.ID, now)
	if err != nil {
		return User{}, "", time.Time{}, err
	}
	return user, rawToken, expiresAt, nil
}

// Authenticate validates a raw session token and returns the associated user.
func (s *Service) Authenticate(ctx context.Context, rawToken string) (User, error) {
	if rawToken == "" {
		return User{}, ErrInvalidCredentials
	}

	tokenHash := hashToken(rawToken)
	sess, user, err := s.store.GetSessionByTokenHash(ctx, tokenHash)
	if errors.Is(err, ErrNotFound) {
		return User{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, err
	}

	if !sess.ExpiresAt.After(s.now()) {
		_ = s.store.DeleteSessionByTokenHash(ctx, tokenHash)
		return User{}, ErrInvalidCredentials
	}
	return user, nil
}

// Logout revokes the session associated with rawToken.
func (s *Service) Logout(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	return s.store.DeleteSessionByTokenHash(ctx, hashToken(rawToken))
}

// VerifyIngestToken validates an OTLP ingest API key against persisted SQLite ingest
// keys using SHA-256 digests and constant-time checks. The key is looked up on every call
// (no caching), so revocation takes effect on the very next request.
func (s *Service) VerifyIngestToken(ctx context.Context, rawToken string) error {
	// Fail closed: an empty token is never valid, whether or not any keys exist.
	if rawToken == "" {
		return ErrInvalidCredentials
	}

	return s.verifyStoredIngestKey(ctx, hashToken(rawToken))
}

func (s *Service) verifyStoredIngestKey(ctx context.Context, tokenHash string) error {
	key, err := s.store.GetIngestKeyByTokenHash(ctx, tokenHash)
	if errors.Is(err, ErrNotFound) {
		return ErrInvalidCredentials
	}
	if err != nil {
		return err
	}
	if key.RevokedAt != nil {
		return ErrInvalidCredentials
	}
	if subtle.ConstantTimeCompare([]byte(key.TokenHash), []byte(tokenHash)) != 1 {
		return ErrInvalidCredentials
	}
	return nil
}

// CreateIngestKey generates and persists a new SQLite-backed ingest API key,
// returning the metadata record and the one-time raw token.
func (s *Service) CreateIngestKey(ctx context.Context, name string) (IngestKey, string, error) {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" || len(trimmedName) > maxIngestKeyNameLen {
		return IngestKey{}, "", ErrInvalidIngestKeyName
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return IngestKey{}, "", fmt.Errorf("generate ingest key token: %w", err)
	}
	rawToken := ingestKeyTokenPrefix + base64.RawURLEncoding.EncodeToString(tokenBytes)

	id, err := randomHexID(16)
	if err != nil {
		return IngestKey{}, "", err
	}

	key := IngestKey{
		ID:        id,
		Name:      trimmedName,
		KeyPrefix: rawToken[:ingestKeyDisplayPrefixLen],
		TokenHash: hashToken(rawToken),
		CreatedAt: s.now(),
	}
	if err := s.store.CreateIngestKey(ctx, key); err != nil {
		return IngestKey{}, "", fmt.Errorf("persist ingest key: %w", err)
	}
	return key, rawToken, nil
}

// ListIngestKeys returns all SQLite-managed ingest API keys (newest first).
func (s *Service) ListIngestKeys(ctx context.Context) ([]IngestKey, error) {
	return s.store.ListIngestKeys(ctx)
}

// RevokeIngestKey revokes an existing SQLite-managed ingest API key immediately.
func (s *Service) RevokeIngestKey(ctx context.Context, id string) (IngestKey, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return IngestKey{}, ErrNotFound
	}
	return s.store.RevokeIngestKey(ctx, trimmedID, s.now())
}

// VerifyAgentToken validates an agent API key against persisted SQLite agent keys. The stored key is looked up on every call (no caching),
// so revocation takes effect on the very next request. Any invalid, unknown, or revoked
// token yields ErrInvalidCredentials.
func (s *Service) VerifyAgentToken(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return ErrInvalidCredentials
	}

	tokenHash := hashToken(rawToken)
	key, err := s.store.GetAgentKeyByTokenHash(ctx, tokenHash)
	if errors.Is(err, ErrNotFound) {
		return ErrInvalidCredentials
	}
	if err != nil {
		return err
	}
	if key.RevokedAt != nil {
		return ErrInvalidCredentials
	}
	if subtle.ConstantTimeCompare([]byte(key.TokenHash), []byte(tokenHash)) != 1 {
		return ErrInvalidCredentials
	}
	return nil
}

// CreateAgentKey generates and persists a new SQLite-backed read-only agent API key,
// returning the metadata record and the one-time raw token (prefix "dpqa_").
func (s *Service) CreateAgentKey(ctx context.Context, name string) (AgentKey, string, error) {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" || len(trimmedName) > maxAgentKeyNameLen {
		return AgentKey{}, "", ErrInvalidAgentKeyName
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return AgentKey{}, "", fmt.Errorf("generate agent key token: %w", err)
	}
	rawToken := agentKeyTokenPrefix + base64.RawURLEncoding.EncodeToString(tokenBytes)

	id, err := randomHexID(16)
	if err != nil {
		return AgentKey{}, "", err
	}

	key := AgentKey{
		ID:        id,
		Name:      trimmedName,
		KeyPrefix: rawToken[:agentKeyDisplayPrefixLen],
		TokenHash: hashToken(rawToken),
		CreatedAt: s.now(),
	}
	if err := s.store.CreateAgentKey(ctx, key); err != nil {
		return AgentKey{}, "", fmt.Errorf("persist agent key: %w", err)
	}
	return key, rawToken, nil
}

// ListAgentKeys returns all SQLite-managed agent API keys (newest first).
func (s *Service) ListAgentKeys(ctx context.Context) ([]AgentKey, error) {
	return s.store.ListAgentKeys(ctx)
}

// RevokeAgentKey revokes an existing SQLite-managed agent API key immediately.
func (s *Service) RevokeAgentKey(ctx context.Context, id string) (AgentKey, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return AgentKey{}, ErrNotFound
	}
	return s.store.RevokeAgentKey(ctx, trimmedID, s.now())
}

func (s *Service) issueSession(ctx context.Context, userID string, now time.Time) (string, time.Time, error) {
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", time.Time{}, fmt.Errorf("generate session token: %w", err)
	}
	rawToken := base64.RawURLEncoding.EncodeToString(tokenBytes)

	sessID, err := randomHexID(16)
	if err != nil {
		return "", time.Time{}, err
	}

	s.mu.RLock()
	ttl := s.sessionTTL
	s.mu.RUnlock()
	expiresAt := now.Add(ttl)
	err = s.store.CreateSession(ctx, Session{
		ID:        sessID,
		UserID:    userID,
		TokenHash: hashToken(rawToken),
		ExpiresAt: expiresAt,
		CreatedAt: now,
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("persist session: %w", err)
	}
	return rawToken, expiresAt, nil
}

func hashToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func randomHexID(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random id: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
