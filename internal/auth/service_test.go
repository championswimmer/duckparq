package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServiceTrustOnFirstUseFlow(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}
	defer store.Close()

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	svc := NewService(store, time.Hour)
	svc.now = func() time.Time { return now }

	if init, err := svc.IsInitialized(ctx); err != nil || init {
		t.Fatalf("IsInitialized = (%v, %v), want (false, nil)", init, err)
	}

	if _, _, _, err := svc.Login(ctx, "super-secret-pw"); !errors.Is(err, ErrSetupRequired) {
		t.Fatalf("Login before setup = %v, want ErrSetupRequired", err)
	}

	user, token, expiresAt, err := svc.SetupInitialAdmin(ctx, "super-secret-pw")
	if err != nil {
		t.Fatalf("SetupInitialAdmin error: %v", err)
	}
	if user.Username != AdminUsername || user.Role != AdminRole || token == "" {
		t.Fatalf("unexpected setup result: user=%+v token=%q", user, token)
	}
	if !expiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("unexpected expiresAt: %v", expiresAt)
	}

	if _, _, _, err := svc.SetupInitialAdmin(ctx, "another-password"); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("second setup = %v, want ErrAlreadyInitialized", err)
	}

	authedUser, err := svc.Authenticate(ctx, token)
	if err != nil || authedUser.ID != user.ID {
		t.Fatalf("Authenticate = (%+v, %v), want user %q", authedUser, err, user.ID)
	}

	if err := svc.Logout(ctx, token); err != nil {
		t.Fatalf("Logout error: %v", err)
	}
	if _, err := svc.Authenticate(ctx, token); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Authenticate after logout = %v, want ErrInvalidCredentials", err)
	}

	// Login with valid password, then advance time past TTL
	_, token2, _, err := svc.Login(ctx, "super-secret-pw")
	if err != nil {
		t.Fatalf("Login error: %v", err)
	}
	now = now.Add(61 * time.Minute)
	if _, err := svc.Authenticate(ctx, token2); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Authenticate expired = %v, want ErrInvalidCredentials", err)
	}
}

func TestServiceEnvBootstrapRotationAndUnset(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "auth.db")

	// 1. Start with DUCKPARQ_ADMIN_PASSWORD set
	store1, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}
	svc1 := NewService(store1, time.Hour)
	active, err := svc1.BootstrapFromEnv(ctx, "initial-env-pass")
	if err != nil || !active {
		t.Fatalf("BootstrapFromEnv = (%v, %v), want (true, nil)", active, err)
	}
	if !svc1.EnvPasswordActive() {
		t.Fatalf("expected EnvPasswordActive() == true")
	}
	_, tok1, _, err := svc1.Login(ctx, "initial-env-pass")
	if err != nil {
		t.Fatalf("Login with initial env password error: %v", err)
	}
	// Restart with same env password -> existing session survives
	active, err = svc1.BootstrapFromEnv(ctx, "initial-env-pass")
	if err != nil || !active {
		t.Fatalf("second BootstrapFromEnv = (%v, %v)", active, err)
	}
	if _, err := svc1.Authenticate(ctx, tok1); err != nil {
		t.Fatalf("expected session to remain valid when env password unchanged, got %v", err)
	}

	// 2. Rotate env password -> old session invalidated, new password works
	if _, err := svc1.BootstrapFromEnv(ctx, "rotated-env-pass"); err != nil {
		t.Fatalf("BootstrapFromEnv rotate error: %v", err)
	}
	if _, err := svc1.Authenticate(ctx, tok1); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected old session invalidated after password rotation, got %v", err)
	}
	if _, _, _, err := svc1.Login(ctx, "rotated-env-pass"); err != nil {
		t.Fatalf("Login with rotated password error: %v", err)
	}
	_ = store1.Close()

	// 3. Restart WITHOUT env password -> DB hash persists, envPasswordActive is false
	store2, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("reopen NewSQLiteStore error: %v", err)
	}
	defer store2.Close()

	svc2 := NewService(store2, time.Hour)
	active, err = svc2.BootstrapFromEnv(ctx, "")
	if err != nil || active {
		t.Fatalf("BootstrapFromEnv empty = (%v, %v), want (false, nil)", active, err)
	}
	if svc2.EnvPasswordActive() {
		t.Fatalf("expected EnvPasswordActive() == false when env var unset")
	}
	if _, _, _, err := svc2.Login(ctx, "rotated-env-pass"); err != nil {
		t.Fatalf("expected persisted password to work after unsetting env var, got %v", err)
	}
}

func TestServiceIngestKeyAuthAndRotation(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}
	defer store.Close()

	now := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	svc := NewService(store, time.Hour)
	svc.now = func() time.Time { return now }

	// 1. Unconfigured: no env keys, no SQLite keys, required=false -> open for local/private dev
	active, err := svc.IsIngestAuthActive(ctx)
	if err != nil || active {
		t.Fatalf("IsIngestAuthActive unconfigured = (%v, %v), want (false, nil)", active, err)
	}
	if err := svc.VerifyIngestToken(ctx, ""); err != nil {
		t.Fatalf("VerifyIngestToken unconfigured = %v, want nil", err)
	}

	// 2. Required=true with no keys -> fail closed
	svc.ConfigureIngestAuth(nil, true)
	active, err = svc.IsIngestAuthActive(ctx)
	if err != nil || !active {
		t.Fatalf("IsIngestAuthActive required = (%v, %v), want (true, nil)", active, err)
	}
	if err := svc.VerifyIngestToken(ctx, ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("VerifyIngestToken empty when required = %v, want ErrInvalidCredentials", err)
	}
	if err := svc.VerifyIngestToken(ctx, "random-token"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("VerifyIngestToken wrong when required = %v, want ErrInvalidCredentials", err)
	}

	// 3. Env keys configured (with required=false)
	svc.ConfigureIngestAuth([]string{"env-token-1", "env-token-2", "env-token-1", "  "}, false)
	if svc.EnvIngestKeyCount() != 2 {
		t.Fatalf("EnvIngestKeyCount = %d, want 2", svc.EnvIngestKeyCount())
	}
	if err := svc.VerifyIngestToken(ctx, "env-token-1"); err != nil {
		t.Fatalf("VerifyIngestToken env-token-1 = %v, want nil", err)
	}
	if err := svc.VerifyIngestToken(ctx, "env-token-2"); err != nil {
		t.Fatalf("VerifyIngestToken env-token-2 = %v, want nil", err)
	}
	if err := svc.VerifyIngestToken(ctx, "wrong-token"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("VerifyIngestToken wrong = %v, want ErrInvalidCredentials", err)
	}

	// 4. SQLite keys also work alongside env keys, and invalid names are rejected
	if _, _, err := svc.CreateIngestKey(ctx, "   "); !errors.Is(err, ErrInvalidIngestKeyName) {
		t.Fatalf("CreateIngestKey blank = %v, want ErrInvalidIngestKeyName", err)
	}
	if _, _, err := svc.CreateIngestKey(ctx, strings.Repeat("a", maxIngestKeyNameLen+1)); !errors.Is(err, ErrInvalidIngestKeyName) {
		t.Fatalf("CreateIngestKey overlong = %v, want ErrInvalidIngestKeyName", err)
	}

	key1, raw1, err := svc.CreateIngestKey(ctx, "  railway-collector  ")
	if err != nil {
		t.Fatalf("CreateIngestKey error: %v", err)
	}
	if !strings.HasPrefix(raw1, ingestKeyTokenPrefix) {
		t.Fatalf("expected token prefix %q, got %q", ingestKeyTokenPrefix, raw1)
	}
	if key1.Name != "railway-collector" || key1.KeyPrefix != raw1[:ingestKeyDisplayPrefixLen] {
		t.Fatalf("unexpected key metadata: %+v", key1)
	}
	if key1.TokenHash == "" || key1.TokenHash == raw1 {
		t.Fatalf("TokenHash must be hashed, got %q", key1.TokenHash)
	}
	if err := svc.VerifyIngestToken(ctx, raw1); err != nil {
		t.Fatalf("VerifyIngestToken sqlite key = %v, want nil", err)
	}

	// 5. Remove env keys, verify SQLite key works, then revoke and ensure fail-closed
	svc.ConfigureIngestAuth(nil, false)
	if err := svc.VerifyIngestToken(ctx, "env-token-1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("VerifyIngestToken removed env key = %v, want ErrInvalidCredentials", err)
	}
	if err := svc.VerifyIngestToken(ctx, raw1); err != nil {
		t.Fatalf("VerifyIngestToken sqlite key without env keys = %v, want nil", err)
	}

	now = now.Add(time.Minute)
	revoked, err := svc.RevokeIngestKey(ctx, key1.ID)
	if err != nil {
		t.Fatalf("RevokeIngestKey error: %v", err)
	}
	if revoked.RevokedAt == nil {
		t.Fatalf("expected non-nil RevokedAt")
	}

	// Critical: revoking the only SQLite key must keep ingest auth active (fail-closed)
	active, err = svc.IsIngestAuthActive(ctx)
	if err != nil || !active {
		t.Fatalf("IsIngestAuthActive after revoking last key = (%v, %v), want (true, nil)", active, err)
	}
	if err := svc.VerifyIngestToken(ctx, raw1); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("VerifyIngestToken revoked key = %v, want ErrInvalidCredentials", err)
	}
	if err := svc.VerifyIngestToken(ctx, ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("VerifyIngestToken empty after revoking last key = %v, want ErrInvalidCredentials", err)
	}
}
