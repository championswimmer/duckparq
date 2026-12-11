package dashboards

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/tags"
)

func openStore(t *testing.T, path string) (*auth.SQLiteStore, *Store) {
	t.Helper()
	authStore, err := auth.NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := tags.NewRegistry(authStore.DB())
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(authStore.DB(), reg)
	if err != nil {
		t.Fatal(err)
	}
	return authStore, store
}

func TestMigrationPersistenceOrderingAndCascade(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "auth.db")
	db, store := openStore(t, path)
	d, err := store.SaveDashboard(ctx, 0, DashboardInput{Name: "Overview", Tags: map[string]string{"project": "one", "lang": "go"}})
	if err != nil {
		t.Fatal(err)
	}
	in := WidgetInput{Title: "Requests", Kind: "line", Width: "half", Query: aggregate.Spec{Signal: "spans", Agg: "count", Range: []byte(`"1h"`), Tags: map[string]string{" Project ": " TWO ", "role": "api"}}}
	first, err := store.SaveWidget(ctx, d.ID, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.SaveWidget(ctx, d.ID, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Reorder(ctx, d.ID, []int64{second.ID, first.ID}); err != nil {
		t.Fatal(err)
	}
	for _, order := range [][]int64{{first.ID, first.ID}, {first.ID, 99999}, {first.ID}, {first.ID, second.ID, 99999}} {
		if err := store.Reorder(ctx, d.ID, order); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid order %v: %v", order, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, store = openStore(t, path)
	defer db.Close()
	detail, err := store.Get(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Name != d.Name || detail.DefaultRange != "1h" || len(detail.Widgets) != 2 || detail.Widgets[0].ID != second.ID || detail.Widgets[1].ID != first.ID || detail.Widgets[1].Position != 1 {
		t.Fatalf("reopened dashboard: %+v", detail)
	}
	w := detail.Widgets[0]
	if !maps.Equal(w.EffectiveTags, map[string]string{"project": "two", "role": "api", "lang": "go"}) || !maps.Equal(w.Query.Tags, map[string]string{"project": "two", "role": "api"}) {
		t.Fatalf("effective tags %v, stored %v", w.EffectiveTags, w.Query.Tags)
	}
	if err := store.DeleteDashboard(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteWidget(ctx, first.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected widget to be deleted by FK: %v", err)
	}
}

func TestDashboardAndWidgetCaps(t *testing.T) {
	db, s := openStore(t, ":memory:")
	defer db.Close()
	ctx := t.Context()
	var d Dashboard
	for i := 0; i < 50; i++ {
		var err error
		d, err = s.SaveDashboard(ctx, 0, DashboardInput{Name: "Board"})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SaveDashboard(ctx, 0, DashboardInput{Name: "One too many"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("dashboard cap: %v", err)
	}
	in := WidgetInput{Title: "Requests", Kind: "stat", Width: "third", Query: aggregate.Spec{Signal: "logs", Agg: "count", Range: []byte(`"1h"`)}}
	for i := 0; i < 20; i++ {
		if _, err := s.SaveWidget(ctx, d.ID, 0, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SaveWidget(ctx, d.ID, 0, in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("widget cap: %v", err)
	}
	if _, err := s.SaveWidget(ctx, 0, 1, in); err != nil {
		t.Fatalf("update at the cap: %v", err)
	}
	if _, err := s.SaveWidget(ctx, d.ID-1, 0, in); err != nil {
		t.Fatalf("separate dashboard: %v", err)
	}
}

func TestDashboardTagsKeepEffectiveQueriesExecutable(t *testing.T) {
	db, s := openStore(t, ":memory:")
	defer db.Close()
	ctx := t.Context()
	d, err := s.SaveDashboard(ctx, 0, DashboardInput{Name: "small"})
	if err != nil {
		t.Fatal(err)
	}
	large := DashboardInput{Name: "large", Tags: map[string]string{}}
	for i := 0; i < 900; i++ {
		large.Tags[fmt.Sprintf("axis-%d", i)] = strings.Repeat("x", 32)
	}
	other, err := s.SaveDashboard(ctx, 0, large)
	if err != nil {
		t.Fatal(err)
	}
	in := WidgetInput{Title: "Requests", Kind: "stat", Width: "third", Query: aggregate.Spec{Signal: "logs", Agg: "count", Range: []byte(`"1h"`)}}
	if _, err := s.SaveWidget(ctx, other.ID, 0, in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversize effective query: %v", err)
	}
	if _, err := s.SaveWidget(ctx, d.ID, 0, in); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveDashboard(ctx, d.ID, large); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversize dashboard update: %v", err)
	}
	unchanged, err := s.Get(ctx, d.ID)
	if err != nil || unchanged.Name != "small" || len(unchanged.Widgets) != 1 {
		t.Fatalf("dashboard rollback: %+v %v", unchanged, err)
	}
}
