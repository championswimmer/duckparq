package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func assertConnectionPragmas(t *testing.T, conn *sql.Conn) {
	t.Helper()
	var foreignKeys, busyTimeout int
	var journalMode string
	if err := conn.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatalf("read foreign_keys: %v", err)
	}
	if err := conn.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	if err := conn.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("read journal_mode: %v", err)
	}
	if foreignKeys != 1 || busyTimeout != sqliteBusyTimeoutMS || journalMode != "wal" {
		t.Fatalf("connection pragmas = foreign_keys:%d busy_timeout:%d journal_mode:%s", foreignKeys, busyTimeout, journalMode)
	}
}

func assertConcurrentRevocation(t *testing.T, verify, revoke func() error) {
	t.Helper()
	const workers = 4
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 25; j++ {
				err := verify()
				if err != nil && !errors.Is(err, ErrInvalidCredentials) {
					errs <- err
					return
				}
			}
		}()
	}
	close(start)
	if err := revoke(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if err := verify(); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("verify after revoke = %v", err)
	}
}

func TestSQLiteStoreConfiguresEveryPhysicalConnection(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "metadata.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db := store.DB()
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)

	conns := make([]*sql.Conn, 4)
	for i := range conns {
		conns[i], err = db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conns[i].Close()
		assertConnectionPragmas(t, conns[i])

		userID := fmt.Sprintf("pragma-user-%d", i)
		if _, err := conns[i].ExecContext(t.Context(), `
			INSERT INTO users(id, username, role, password_hash, created_at, updated_at)
			VALUES (?, ?, 'admin', 'hash', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
			userID, userID); err != nil {
			t.Fatal(err)
		}
		if _, err := conns[i].ExecContext(t.Context(), `
			INSERT INTO sessions(id, user_id, token_hash, expires_at, created_at)
			VALUES (?, ?, ?, '2027-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
			"session-"+userID, userID, "token-"+userID); err != nil {
			t.Fatal(err)
		}
		if _, err := conns[i].ExecContext(t.Context(), "DELETE FROM users WHERE id=?", userID); err != nil {
			t.Fatal(err)
		}
		var sessions int
		if err := conns[i].QueryRowContext(t.Context(), "SELECT count(*) FROM sessions WHERE user_id=?", userID).Scan(&sessions); err != nil {
			t.Fatal(err)
		}
		if sessions != 0 {
			t.Fatalf("connection %d did not enforce foreign key cascade", i)
		}
	}
	for _, conn := range conns {
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}

	// Discard every idle connection. Each verification below therefore checks a
	// replacement opened by database/sql, not just the original pool member.
	db.SetMaxIdleConns(0)
	for i := 0; i < 4; i++ {
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		assertConnectionPragmas(t, conn)
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSQLiteStoreKeepsOneConnectionForMemory(t *testing.T) {
	for _, dsn := range []string{
		":memory:",
		":memory:?cache=shared",
		"file::memory:?cache=shared",
		"file:metadata?mode=memory&cache=shared",
	} {
		t.Run(dsn, func(t *testing.T) {
			store, err := NewSQLiteStore(dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if got := store.DB().Stats().MaxOpenConnections; got != 1 {
				t.Fatalf("MaxOpenConnections = %d, want 1", got)
			}
			if _, err := store.DB().ExecContext(t.Context(), "CREATE TABLE pool_memory_test (id INTEGER)"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConfigureSQLiteDSNRejectsConflictingPragmas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metadata.db")
	conflicts := []string{
		"_foreign_keys=off",
		"_fk=0",
		"_busy_timeout=1",
		"_timeout=1",
		"_journal_mode=DELETE",
		"_journal=OFF",
		"_pragma=foreign_keys%28off%29",
		"_pragma=busy_timeout%3D1",
		"_pragma=journal_mode%28MEMORY%29",
		"_pragma=main.JOURNAL_MODE%3DWAL2",
		"_pragma=FOREIGN_KEYS%3Doff",
		"_fk=on&_pragma=busy_timeout%3D1",
	}
	for _, rawQuery := range conflicts {
		t.Run(rawQuery, func(t *testing.T) {
			_, err := NewSQLiteStore(path + "?" + rawQuery)
			if err == nil || !strings.Contains(err.Error(), "reserved") {
				t.Fatalf("NewSQLiteStore conflict = %v, want reserved-parameter error", err)
			}
		})
	}

	// Unrelated caller configuration remains supported, while our enforced
	// settings are canonical regardless of the caller's parameter order.
	store, err := NewSQLiteStore(path + "?_pragma=synchronous%28NORMAL%29")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	conn, err := store.DB().Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	assertConnectionPragmas(t, conn)
	var synchronous int
	if err := conn.QueryRowContext(t.Context(), "PRAGMA synchronous").Scan(&synchronous); err != nil {
		t.Fatal(err)
	}
	if synchronous != 1 {
		t.Fatalf("unrelated synchronous pragma = %d, want NORMAL (1)", synchronous)
	}
}

func TestConfigureSQLiteDSNMemoryAndPathSemantics(t *testing.T) {
	tempRoot := t.TempDir()
	relativeTarget := filepath.Join(tempRoot, "relative decoded", "metadata.db")
	absoluteTarget := filepath.Join(tempRoot, "absolute decoded", "metadata.db")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, relativeTarget)
	if err != nil {
		t.Fatal(err)
	}
	relativeURI := "file:" + strings.ReplaceAll(filepath.ToSlash(relative), " ", "%20")
	absoluteURI := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absoluteTarget)}).String()
	absoluteOpaqueURI := "file:" + strings.ReplaceAll(filepath.ToSlash(absoluteTarget), " ", "%20")
	plainPath := filepath.Join(tempRoot, "plain-mode", "metadata.db")

	tests := []struct {
		name       string
		input      string
		wantMemory bool
		wantDir    string
		wantFile   string
	}{
		{
			name: ":memory: with query", input: ":memory:?cache=shared",
			wantMemory: true,
		},
		{
			name: "file URI mode memory", input: "file:bench-memory?mode=memory&cache=shared",
			wantMemory: true,
		},
		{
			name: "file memory URI with query", input: "file::memory:?cache=shared",
			wantMemory: true,
		},
		{
			name: "plain path mode is not memory", input: plainPath + "?mode=memory",
			wantDir: filepath.Dir(plainPath), wantFile: plainPath,
		},
		{
			name: "relative decoded file URI", input: relativeURI,
			wantDir: filepath.Dir(relative), wantFile: relativeTarget,
		},
		{
			name: "absolute decoded file URI", input: absoluteURI,
			wantDir: filepath.Dir(absoluteTarget), wantFile: absoluteTarget,
		},
		{
			name: "absolute opaque decoded file URI", input: absoluteOpaqueURI,
			wantDir: filepath.Dir(absoluteTarget), wantFile: absoluteTarget,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, memory, dir, err := configureSQLiteDSN(test.input)
			if err != nil {
				t.Fatal(err)
			}
			if memory != test.wantMemory {
				t.Fatalf("memory = %v, want %v", memory, test.wantMemory)
			}
			if dir != test.wantDir {
				t.Fatalf("dir = %q, want %q", dir, test.wantDir)
			}
			store, err := NewSQLiteStore(test.input)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			if test.wantFile != "" {
				if info, err := os.Stat(test.wantFile); err != nil || info.IsDir() {
					t.Fatalf("expected decoded database file %q: info=%v err=%v", test.wantFile, info, err)
				}
			}
		})
	}
}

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

	// Revoke k2 as well.
	if _, err := store.RevokeIngestKey(ctx, "key-2", revokedAt1.Add(2*time.Minute)); err != nil {
		t.Fatalf("RevokeIngestKey k2 error: %v", err)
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

func TestSQLiteStoreConcurrentReadsAndWritesRemainBusySafe(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "concurrent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.DB().SetMaxOpenConns(4)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	now := time.Now().UTC()
	if err := store.CreateInitialAdmin(ctx, User{
		ID: "admin", Username: AdminUsername, Role: AdminRole, PasswordHash: "hash",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	shared := IngestKey{
		ID: "shared", Name: "shared", KeyPrefix: "dpq_test",
		TokenHash: "shared-key", CreatedAt: now,
	}
	if err := store.CreateIngestKey(ctx, shared); err != nil {
		t.Fatal(err)
	}
	const readers, writers, iterations = 4, 4, 100
	for i := 0; i < 2; i++ {
		if err := store.CreateSession(ctx, Session{
			ID: fmt.Sprintf("session-%d", i), UserID: "admin",
			TokenHash: fmt.Sprintf("session-%d", i), ExpiresAt: now.Add(time.Hour), CreatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, readers+writers)
	for worker := 0; worker < readers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				_, _, err := store.GetSessionByTokenHash(ctx, fmt.Sprintf("session-%d", worker%2))
				if err != nil && !errors.Is(err, ErrNotFound) {
					errs <- fmt.Errorf("read session: %w", err)
					return
				}
				_, err = store.GetIngestKeyByTokenHash(ctx, "shared-key")
				if err != nil {
					errs <- fmt.Errorf("read key: %w", err)
					return
				}
			}
		}(worker)
	}
	for worker := 0; worker < writers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				key := IngestKey{
					ID:   fmt.Sprintf("key-%d-%d", worker, i),
					Name: "concurrent", KeyPrefix: "dpq_test",
					TokenHash: fmt.Sprintf("hash-%d-%d", worker, i),
					CreatedAt: now.Add(time.Duration(worker*iterations+i) * time.Nanosecond),
				}
				if err := store.CreateIngestKey(ctx, key); err != nil {
					errs <- fmt.Errorf("create key: %w", err)
					return
				}
				if _, err := store.RevokeIngestKey(ctx, key.ID, now.Add(time.Second)); err != nil {
					errs <- fmt.Errorf("revoke key: %w", err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if stats := store.DB().Stats(); stats.WaitCount == 0 {
		// Pool contention is expected under this deliberately concurrent workload.
		t.Log("database/sql reported no pool waits")
	}
}

func TestServiceRevocationAndExpiryAreImmediate(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "revocation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.DB().SetMaxOpenConns(4)
	service := NewService(store, time.Minute)
	ctx := t.Context()

	now := time.Now().UTC()
	if err := store.CreateInitialAdmin(ctx, User{
		ID: "admin", Username: AdminUsername, Role: AdminRole, PasswordHash: "hash",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	const rawSession = "raw-session"
	if err := store.CreateSession(ctx, Session{
		ID: "active", UserID: "admin", TokenHash: hashToken(rawSession),
		ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, rawSession); err != nil {
		t.Fatal(err)
	}
	assertConcurrentRevocation(t,
		func() error {
			_, err := service.Authenticate(ctx, rawSession)
			return err
		},
		func() error { return service.Logout(ctx, rawSession) },
	)

	const expiredToken = "expired-session"
	if err := store.CreateSession(ctx, Session{
		ID: "expired", UserID: "admin", TokenHash: hashToken(expiredToken),
		ExpiresAt: now.Add(-time.Second), CreatedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, expiredToken); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expired session authenticate = %v", err)
	}
	if _, _, err := store.GetSessionByTokenHash(ctx, hashToken(expiredToken)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session remained: %v", err)
	}

	for _, kind := range []string{"ingest", "agent"} {
		var id, raw string
		if kind == "ingest" {
			key, token, err := service.CreateIngestKey(ctx, "reader")
			if err != nil {
				t.Fatal(err)
			}
			id, raw = key.ID, token
		} else {
			key, token, err := service.CreateAgentKey(ctx, "reader")
			if err != nil {
				t.Fatal(err)
			}
			id, raw = key.ID, token
		}
		verify := service.VerifyIngestToken
		revoke := func() error {
			_, err := service.RevokeIngestKey(ctx, id)
			return err
		}
		if kind == "agent" {
			verify = service.VerifyAgentToken
			revoke = func() error {
				_, err := service.RevokeAgentKey(ctx, id)
				return err
			}
		}
		if err := verify(ctx, raw); err != nil {
			t.Fatalf("%s key initial verify: %v", kind, err)
		}
		assertConcurrentRevocation(t, func() error { return verify(ctx, raw) }, revoke)
	}
}
