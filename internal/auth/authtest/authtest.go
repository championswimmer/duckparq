// Package authtest seeds API keys with known raw tokens into an auth.Store for tests.
//
// Production code never accepts caller-chosen tokens: keys are minted by auth.Service
// with random secrets. Tests that need a fixed, readable token insert a normal key row
// (with its SHA-256 hash) through the public Store interface instead.
package authtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/auth"
)

func hash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func newKey(name, raw string) auth.IngestKey {
	prefix := raw
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	return auth.IngestKey{
		ID:        "test-" + hash(raw)[:16],
		Name:      name,
		KeyPrefix: prefix,
		TokenHash: hash(raw),
		CreatedAt: time.Now().UTC(),
	}
}

// SeedIngestKey stores an active ingest key whose raw token is raw.
func SeedIngestKey(t testing.TB, store auth.Store, name, raw string) auth.IngestKey {
	t.Helper()
	key := newKey(name, raw)
	if err := store.CreateIngestKey(context.Background(), key); err != nil {
		t.Fatalf("seed ingest key %q: %v", name, err)
	}
	return key
}

// SeedAgentKey stores an active read-only agent key whose raw token is raw.
func SeedAgentKey(t testing.TB, store auth.Store, name, raw string) auth.AgentKey {
	t.Helper()
	key := auth.AgentKey(newKey(name, raw))
	if err := store.CreateAgentKey(context.Background(), key); err != nil {
		t.Fatalf("seed agent key %q: %v", name, err)
	}
	return key
}
