package auth

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func newAgentTestService(t *testing.T) (*Service, *SQLiteStore) {
	t.Helper()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return NewService(store, time.Hour), store
}

func TestAgentKeyLifecycle(t *testing.T) {
	svc, _ := newAgentTestService(t)
	ctx := t.Context()

	if _, _, err := svc.CreateAgentKey(ctx, "   "); !errors.Is(err, ErrInvalidAgentKeyName) {
		t.Fatalf("blank name err = %v", err)
	}
	if _, _, err := svc.CreateAgentKey(ctx, strings.Repeat("x", 129)); !errors.Is(err, ErrInvalidAgentKeyName) {
		t.Fatalf("long name err = %v", err)
	}

	key, token, err := svc.CreateAgentKey(ctx, " bot ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(token, "dpqa_") || key.Name != "bot" || key.KeyPrefix != token[:12] || key.TokenHash == "" {
		t.Fatalf("unexpected key %+v token %q", key, token[:5])
	}
	if err := svc.VerifyAgentToken(ctx, token); err != nil {
		t.Fatalf("verify = %v", err)
	}
	// Separate stores: an agent key is not an ingest key and vice versa.
	if err := svc.VerifyIngestToken(ctx, token); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("agent token as ingest = %v", err)
	}
	_, ingestToken, err := svc.CreateIngestKey(ctx, "ing")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.VerifyAgentToken(ctx, ingestToken); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("ingest token as agent = %v", err)
	}

	for _, bad := range []string{"", "dpqa_unknown", token + "x"} {
		if err := svc.VerifyAgentToken(ctx, bad); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("verify %q = %v", bad, err)
		}
	}

	keys, err := svc.ListAgentKeys(ctx)
	if err != nil || len(keys) != 1 {
		t.Fatalf("list = %v, %v", keys, err)
	}

	revoked, err := svc.RevokeAgentKey(ctx, key.ID)
	if err != nil || revoked.RevokedAt == nil {
		t.Fatalf("revoke = %+v, %v", revoked, err)
	}
	first := *revoked.RevokedAt
	again, err := svc.RevokeAgentKey(ctx, key.ID)
	if err != nil || !again.RevokedAt.Equal(first) {
		t.Fatalf("second revoke should be idempotent: %+v, %v", again, err)
	}
	if err := svc.VerifyAgentToken(ctx, token); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("verify revoked = %v", err)
	}
	if _, err := svc.RevokeAgentKey(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke missing = %v", err)
	}
	if _, err := svc.RevokeAgentKey(ctx, "  "); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke blank = %v", err)
	}
}

func TestConfigureAgentAuthEnvKeys(t *testing.T) {
	svc, _ := newAgentTestService(t)
	svc.ConfigureAgentAuth([]string{" a ", "", "b", "a"})
	if got := svc.EnvAgentKeyCount(); got != 2 {
		t.Fatalf("EnvAgentKeyCount = %d, want 2", got)
	}
	if got := svc.EnvIngestKeyCount(); got != 0 {
		t.Fatalf("ingest env count = %d, want 0", got)
	}
	for _, tok := range []string{"a", "b"} {
		if err := svc.VerifyAgentToken(t.Context(), tok); err != nil {
			t.Fatalf("verify %q = %v", tok, err)
		}
	}
	if err := svc.VerifyAgentToken(t.Context(), "c"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("verify c = %v", err)
	}
	if err := svc.VerifyIngestToken(t.Context(), "a"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("env agent key accepted for ingest: %v", err)
	}
}

func TestAgentKeysTableMigratesExistingDB(t *testing.T) {
	path := t.TempDir() + "/auth.db"
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`DROP TABLE agent_keys`); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	store, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer store.Close()
	keys, err := store.ListAgentKeys(t.Context())
	if err != nil || len(keys) != 0 {
		t.Fatalf("ListAgentKeys after migration = %v, %v", keys, err)
	}
}
