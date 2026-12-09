package auth

import (
	"context"
	"errors"
	"path/filepath"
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
