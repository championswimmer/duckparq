package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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
)

// Service coordinates single-admin onboarding, env-var bootstrapping, login, and sessions.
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

	expiresAt := now.Add(s.sessionTTL)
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
