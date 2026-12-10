package auth

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSQLiteStorePersistenceAcrossReopen(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "nested", "duckparq_auth.db")

	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}

	has, err := store.HasAnyUser(ctx)
	if err != nil || has {
		t.Fatalf("HasAnyUser = (%v, %v), want (false, nil)", has, err)
	}

	now := time.Now().UTC().Truncate(time.Nanosecond)
	u := User{
		ID:           "user-1",
		Username:     AdminUsername,
		Role:         AdminRole,
		PasswordHash: "hashed-pw",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := store.CreateInitialAdmin(ctx, u); err != nil {
		t.Fatalf("CreateInitialAdmin error: %v", err)
	}

	sess := Session{
		ID:        "sess-1",
		UserID:    u.ID,
		TokenHash: "tok-hash-1",
		ExpiresAt: now.Add(time.Hour),
		CreatedAt: now,
	}
	if err := store.CreateSession(ctx, sess); err != nil {
		t.Fatalf("CreateSession error: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close error: %v", err)
	}

	// Reopen DB from disk
	reopened, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("reopen NewSQLiteStore error: %v", err)
	}
	defer reopened.Close()

	has, err = reopened.HasAnyUser(ctx)
	if err != nil || !has {
		t.Fatalf("HasAnyUser after reopen = (%v, %v), want (true, nil)", has, err)
	}

	gotUser, err := reopened.GetUserByUsername(ctx, AdminUsername)
	if err != nil {
		t.Fatalf("GetUserByUsername error: %v", err)
	}
	if gotUser.ID != u.ID || gotUser.PasswordHash != u.PasswordHash {
		t.Fatalf("unexpected user after reopen: %+v", gotUser)
	}

	gotSess, sessUser, err := reopened.GetSessionByTokenHash(ctx, "tok-hash-1")
	if err != nil {
		t.Fatalf("GetSessionByTokenHash error: %v", err)
	}
	if gotSess.ID != sess.ID || sessUser.ID != u.ID {
		t.Fatalf("unexpected session/user: %+v / %+v", gotSess, sessUser)
	}
}

func TestSQLiteStoreConcurrentCreateInitialAdmin(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}
	defer store.Close()

	const workers = 8
	var wg sync.WaitGroup
	results := make(chan error, workers)

	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			now := time.Now().UTC()
			err := store.CreateInitialAdmin(ctx, User{
				ID:           string(rune('a' + idx)),
				Username:     AdminUsername,
				Role:         AdminRole,
				PasswordHash: "hash",
				CreatedAt:    now,
				UpdatedAt:    now,
			})
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)

	var successes, alreadyInit int
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrAlreadyInitialized):
			alreadyInit++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if successes != 1 || alreadyInit != workers-1 {
		t.Fatalf("got %d successes and %d ErrAlreadyInitialized, want 1 and %d", successes, alreadyInit, workers-1)
	}
}

func TestSQLiteStoreSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.CreateInitialAdmin(ctx, User{
		ID:           "admin-1",
		Username:     AdminUsername,
		Role:         AdminRole,
		PasswordHash: "h1",
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("CreateInitialAdmin error: %v", err)
	}

	if err := store.CreateSession(ctx, Session{
		ID:        "expired",
		UserID:    "admin-1",
		TokenHash: "h-exp",
		ExpiresAt: now.Add(-time.Minute),
		CreatedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("CreateSession expired error: %v", err)
	}

	if err := store.CreateSession(ctx, Session{
		ID:        "active",
		UserID:    "admin-1",
		TokenHash: "h-act",
		ExpiresAt: now.Add(time.Hour),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("CreateSession active error: %v", err)
	}

	if err := store.DeleteExpiredSessions(ctx, now); err != nil {
		t.Fatalf("DeleteExpiredSessions error: %v", err)
	}

	if _, _, err := store.GetSessionByTokenHash(ctx, "h-exp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected expired session deleted, got err=%v", err)
	}
	if _, _, err := store.GetSessionByTokenHash(ctx, "h-act"); err != nil {
		t.Fatalf("expected active session present, got err=%v", err)
	}

	if err := store.DeleteSessionByTokenHash(ctx, "h-act"); err != nil {
		t.Fatalf("DeleteSessionByTokenHash error: %v", err)
	}
	if _, _, err := store.GetSessionByTokenHash(ctx, "h-act"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected active session deleted, got err=%v", err)
	}
}

func TestSQLiteStoreIngestKeysLifecycleAndPersistence(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ingest_auth.db")

	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}

	has, err := store.HasAnyIngestKey(ctx)
	if err != nil || has {
		t.Fatalf("HasAnyIngestKey = (%v, %v), want (false, nil)", has, err)
	}

	keys, err := store.ListIngestKeys(ctx)
	if err != nil {
		t.Fatalf("ListIngestKeys empty error: %v", err)
	}
	if keys == nil || len(keys) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", keys)
	}

	if _, err := store.RevokeIngestKey(ctx, "missing", time.Now().UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RevokeIngestKey missing = %v, want ErrNotFound", err)
	}

	t1 := time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)
	k1 := IngestKey{
		ID:        "key-1",
		Name:      "prod-collector",
		KeyPrefix: "dpq_abcdef12",
		TokenHash: "hash-1",
		CreatedAt: t1,
	}
	if err := store.CreateIngestKey(ctx, k1); err != nil {
		t.Fatalf("CreateIngestKey k1 error: %v", err)
	}

	t2 := t1.Add(time.Minute)
	k2 := IngestKey{
		ID:        "key-2",
		Name:      "staging-collector",
		KeyPrefix: "dpq_98765432",
		TokenHash: "hash-2",
		CreatedAt: t2,
	}
	if err := store.CreateIngestKey(ctx, k2); err != nil {
		t.Fatalf("CreateIngestKey k2 error: %v", err)
	}

	has, err = store.HasAnyIngestKey(ctx)
	if err != nil || !has {
		t.Fatalf("HasAnyIngestKey = (%v, %v), want (true, nil)", has, err)
	}

	got, err := store.GetIngestKeyByTokenHash(ctx, "hash-1")
	if err != nil {
		t.Fatalf("GetIngestKeyByTokenHash error: %v", err)
	}
	if got.ID != "key-1" || got.Name != "prod-collector" || got.RevokedAt != nil {
		t.Fatalf("unexpected key: %+v", got)
	}
	if _, err := store.GetIngestKeyByTokenHash(ctx, "unknown"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetIngestKeyByTokenHash unknown = %v, want ErrNotFound", err)
	}

	// Revoke k1 and verify idempotent re-revoke preserves original timestamp.
	revokedAt1 := t2.Add(time.Minute)
	revoked, err := store.RevokeIngestKey(ctx, "key-1", revokedAt1)
	if err != nil {
		t.Fatalf("RevokeIngestKey error: %v", err)
	}
	if revoked.RevokedAt == nil || !revoked.RevokedAt.Equal(revokedAt1) {
		t.Fatalf("expected revokedAt=%v, got %v", revokedAt1, revoked.RevokedAt)
	}

	revokedAgain, err := store.RevokeIngestKey(ctx, "key-1", revokedAt1.Add(time.Hour))
	if err != nil {
		t.Fatalf("second RevokeIngestKey error: %v", err)
	}
	if revokedAgain.RevokedAt == nil || !revokedAgain.RevokedAt.Equal(revokedAt1) {
		t.Fatalf("expected original revokedAt=%v preserved, got %v", revokedAt1, revokedAgain.RevokedAt)
	}

	// Revoke k2 as well and verify HasAnyIngestKey stays true (fail-closed).
	if _, err := store.RevokeIngestKey(ctx, "key-2", revokedAt1.Add(2*time.Minute)); err != nil {
		t.Fatalf("RevokeIngestKey k2 error: %v", err)
	}
	has, err = store.HasAnyIngestKey(ctx)
	if err != nil || !has {
		t.Fatalf("HasAnyIngestKey after all revoked = (%v, %v), want (true, nil)", has, err)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close error: %v", err)
	}

	reopened, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("reopen NewSQLiteStore error: %v", err)
	}
	defer reopened.Close()

	list, err := reopened.ListIngestKeys(ctx)
	if err != nil {
		t.Fatalf("ListIngestKeys after reopen error: %v", err)
	}
	if len(list) != 2 || list[0].ID != "key-2" || list[1].ID != "key-1" {
		t.Fatalf("unexpected key order after reopen: %+v", list)
	}
	if list[0].RevokedAt == nil || list[1].RevokedAt == nil {
		t.Fatalf("expected revoked timestamps preserved across reopen: %+v", list)
	}
}
