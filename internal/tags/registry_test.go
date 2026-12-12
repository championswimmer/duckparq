package tags_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/tags"
)

func TestRegistryPersistsAlongsideAuth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.db")
	open := func() (*auth.SQLiteStore, *tags.Registry) {
		store, err := auth.NewSQLiteStore(path)
		if err != nil {
			t.Fatal(err)
		}
		reg, err := tags.NewRegistry(store.DB())
		if err != nil {
			t.Fatal(err)
		}
		return store, reg
	}
	store, reg := open()
	if err := reg.Replace(t.Context(), "api", map[string]string{"lang": "go"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, reg = open()
	defer store.Close()
	snapshot, err := reg.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.GroupValue("api", "lang") != "go" || snapshot.GroupValue("api", "role") != "(untagged)" || snapshot.GroupValue("unknown", "lang") != "(untagged)" {
		t.Fatalf("unexpected grouping in restored registry: %v", snapshot)
	}
}

func TestRegistryConcurrentCapsAndImmediateVisibility(t *testing.T) {
	store, err := auth.NewSQLiteStore(filepath.Join(t.TempDir(), "tags.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.DB().SetMaxOpenConns(4)
	reg, err := tags.NewRegistry(store.DB())
	if err != nil {
		t.Fatal(err)
	}

	// Seed nineteen values, then race eight different services for the last
	// globally available value. Exactly one transaction may commit.
	for i := 0; i < 19; i++ {
		if err := reg.Replace(t.Context(), fmt.Sprintf("seed-%d", i), map[string]string{"keep": fmt.Sprintf("v-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	const contenders = 8
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	results := make(chan error, 2*contenders)
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			service := fmt.Sprintf("contender-%d", i)
			err := reg.Replace(ctx, service, map[string]string{"keep": fmt.Sprintf("new-%d", i)})
			results <- err
			if err == nil {
				snapshot, snapshotErr := reg.Snapshot(ctx)
				if snapshotErr != nil {
					results <- snapshotErr
					return
				}
				if snapshot[service]["keep"] != fmt.Sprintf("new-%d", i) {
					results <- fmt.Errorf("successful replacement not immediately visible")
				}
			}
		}(i)
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, tags.ErrInvalid):
		default:
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("successful writes = %d, want 1", successes)
	}
	snapshot, err := reg.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if values := snapshot.Axes()["keep"]; len(values) != 20 {
		t.Fatalf("values after contention = %d, want 20: %v", len(values), values)
	}

	// Failed replacements roll back the old service value, while a later
	// successful replacement becomes visible to the very next snapshot.
	winner, loser := "", ""
	for i := 0; i < contenders; i++ {
		service := fmt.Sprintf("contender-%d", i)
		if snapshot[service]["keep"] != "" {
			winner = service
		} else {
			loser = service
		}
	}
	if winner == "" {
		t.Fatal("missing winning service")
	}
	if err := reg.Replace(ctx, loser, map[string]string{"keep": "over-cap"}); !errors.Is(err, tags.ErrInvalid) {
		t.Fatalf("over-cap replace = %v", err)
	}
	after, err := reg.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after[loser] != nil {
		t.Fatalf("failed replacement leaked tags: %v", after[loser])
	}
	oldWinner := snapshot[winner]["keep"]
	invalid := map[string]string{
		"keep": "replacement", "two": "2", "three": "3",
		"four": "4", "five": "5", "six": "6",
	}
	if err := reg.Replace(ctx, winner, invalid); !errors.Is(err, tags.ErrInvalid) {
		t.Fatalf("six-axis replace = %v", err)
	}
	after, err = reg.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after[winner]["keep"] != oldWinner || len(after[winner]) != 1 {
		t.Fatalf("failed transaction changed existing tags: %v", after[winner])
	}
	if err := reg.Replace(ctx, winner, map[string]string{"keep": "replacement"}); err != nil {
		t.Fatal(err)
	}
	after, err = reg.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after[winner]["keep"] != "replacement" {
		t.Fatalf("latest successful replacement not visible: %v", after[winner])
	}
}

func TestRegistryAtomicallyUpdatesOneAxis(t *testing.T) {
	store, err := auth.NewSQLiteStore(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := tags.NewRegistry(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Replace(t.Context(), "api", map[string]string{"project": "one", "role": "worker"}); err != nil {
		t.Fatal(err)
	}
	next := "api"
	if err := reg.Update(t.Context(), "api", " role ", &next); err != nil {
		t.Fatal(err)
	}
	snapshot, err := reg.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot["api"]["project"] != "one" || snapshot["api"]["role"] != "api" {
		t.Fatalf("atomic update overwrote unrelated tags: %v", snapshot)
	}
	if err := reg.Update(t.Context(), "api", "role", nil); err != nil {
		t.Fatal(err)
	}
	snapshot, err = reg.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := snapshot["api"]["role"]; exists || snapshot["api"]["project"] != "one" {
		t.Fatalf("atomic removal changed the wrong tags: %v", snapshot)
	}
}
