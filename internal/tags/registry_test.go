package tags_test

import (
	"path/filepath"
	"testing"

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
