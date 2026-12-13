package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

func TestDuckLakeTraceSearchAndExactDetail(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	opts := DuckLakeOptions{
		CatalogPath: filepath.Join(tmp, "catalog.ducklake"),
		DataPath:    filepath.Join(tmp, "ducklake_data"),
	}
	engine, err := NewDuckLakeEngine(opts)
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}

	root, childA, childB := traceAcceptanceSpans()
	if err := engine.FlushBatch(ctx, ingest.Batch{Spans: []ingest.Span{root, childA}}); err != nil {
		t.Fatalf("FlushBatch(first): %v", err)
	}
	if err := engine.FlushBatch(ctx, ingest.Batch{Spans: []ingest.Span{childA, childB}}); err != nil {
		t.Fatalf("FlushBatch(second): %v", err)
	}

	hasError := true
	minElapsed := 119.0
	maxElapsed := 121.0
	params := QueryParams{
		TaggedServices: []string{"payments"},
		Operation:      "payments.charge",
		Start:          childA.StartTime.Add(-time.Millisecond),
		End:            childA.StartTime.Add(time.Millisecond),
		Limit:          10,
		HasError:       &hasError,
		MinElapsedMs:   &minElapsed,
		MaxElapsedMs:   &maxElapsed,
	}

	q, args, err := traceSearchSQL(params, 11)
	if err != nil {
		t.Fatalf("traceSearchSQL: %v", err)
	}
	plan := explainSQL(t, ctx, engine.db, q, args...)
	t.Logf("bounded trace search plan:\n%s", plan)

	start := time.Now()
	page, err := engine.QueryTraces(ctx, params)
	t.Logf("bounded trace search elapsed=%s", time.Since(start))
	if err != nil {
		t.Fatalf("QueryTraces: %v", err)
	}
	assertAcceptanceSummary(t, page)

	raw, err := engine.QuerySpans(ctx, QueryParams{Service: "payments", Limit: 10})
	if err != nil {
		t.Fatalf("QuerySpans: %v", err)
	}
	if len(raw) != 3 {
		t.Fatalf("raw QuerySpans deduplicated unexpectedly: got %d rows", len(raw))
	}

	if err := engine.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	engine, err = NewDuckLakeEngine(opts)
	if err != nil {
		t.Fatalf("reopen NewDuckLakeEngine: %v", err)
	}
	defer func() { _ = engine.Close() }()

	start = time.Now()
	limited, err := engine.QueryTrace(ctx, TraceDetailParams{TraceID: root.TraceID, Limit: 2})
	t.Logf("exact trace lookup after reopen elapsed=%s", time.Since(start))
	if err != nil {
		t.Fatalf("QueryTrace(limited): %v", err)
	}
	if !limited.Truncated || len(limited.Spans) != 2 {
		t.Fatalf("limited detail = %+v, want two spans and truncated=true", limited)
	}
	if got := spanIDs(limited.Spans); !reflect.DeepEqual(got, []string{"root", "child-a"}) {
		t.Fatalf("stable limited detail order = %v", got)
	}

	detail, err := engine.QueryTrace(ctx, TraceDetailParams{TraceID: root.TraceID, Limit: 10})
	if err != nil {
		t.Fatalf("QueryTrace: %v", err)
	}
	if detail.Truncated || len(detail.Spans) != 3 {
		t.Fatalf("detail = %+v, want three deduplicated spans", detail)
	}
	if got := spanIDs(detail.Spans); !reflect.DeepEqual(got, []string{"root", "child-a", "child-b"}) {
		t.Fatalf("stable detail order = %v", got)
	}
}

func TestMemoryTraceSearchCursorAndRootConditions(t *testing.T) {
	engine := NewMemoryStubEngine()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	spans := []ingest.Span{
		{TraceID: "trace-b", SpanID: "b-root", ServiceName: "svc", Name: "op", StartTime: at, EndTime: at.Add(time.Millisecond), StatusCode: "OK"},
		{TraceID: "trace-a", SpanID: "a-root", ServiceName: "svc", Name: "op", StartTime: at, EndTime: at.Add(time.Millisecond), StatusCode: "OK"},
		{TraceID: "trace-c", SpanID: "c-root", ServiceName: "svc", Name: "op", StartTime: at.Add(-time.Second), EndTime: at.Add(-time.Second).Add(time.Millisecond), StatusCode: "OK"},
		{TraceID: "trace-missing", SpanID: "missing-child", ParentSpanID: "not-retained", ServiceName: "svc", Name: "op", StartTime: at.Add(-2 * time.Second), EndTime: at.Add(-2 * time.Second).Add(time.Millisecond), StatusCode: "OK"},
		{TraceID: "trace-multiple", SpanID: "multiple-z", ServiceName: "z", Name: "z-op", StartTime: at, EndTime: at.Add(time.Millisecond), StatusCode: "OK"},
		{TraceID: "trace-multiple", SpanID: "multiple-a", ServiceName: "a", Name: "a-op", StartTime: at, EndTime: at.Add(time.Millisecond), StatusCode: "ERROR"},
	}
	if err := engine.InsertSpans(t.Context(), spans); err != nil {
		t.Fatal(err)
	}

	first, err := engine.QueryTraces(t.Context(), QueryParams{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Traces) != 1 || first.Traces[0].TraceID != "trace-a" || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	second, err := engine.QueryTraces(t.Context(), QueryParams{Limit: 1, Cursor: first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Traces) != 1 || second.Traces[0].TraceID != "trace-b" {
		t.Fatalf("second page = %+v", second)
	}
	third, err := engine.QueryTraces(t.Context(), QueryParams{Limit: 2, Cursor: second.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if got := []string{third.Traces[0].TraceID, third.Traces[1].TraceID}; !reflect.DeepEqual(got, []string{"trace-multiple", "trace-c"}) {
		t.Fatalf("third page order = %v", got)
	}

	missing, err := engine.QueryTraces(t.Context(), QueryParams{TraceID: "trace-missing"})
	if err != nil || len(missing.Traces) != 1 ||
		missing.Traces[0].RootCondition != TraceRootMissing ||
		missing.Traces[0].RootSpanID != "missing-child" {
		t.Fatalf("missing-root summary = %+v, %v", missing, err)
	}
	multiple, err := engine.QueryTraces(t.Context(), QueryParams{TraceID: "trace-multiple"})
	if err != nil || len(multiple.Traces) != 1 ||
		multiple.Traces[0].RootCondition != TraceRootMultiple ||
		multiple.Traces[0].RootSpanID != "multiple-a" ||
		multiple.Traces[0].RootService != "a" {
		t.Fatalf("multiple-root summary = %+v, %v", multiple, err)
	}
	if _, err := engine.QueryTraces(t.Context(), QueryParams{Cursor: "not-a-cursor"}); !errors.Is(err, ErrInvalidTraceCursor) {
		t.Fatalf("invalid cursor error = %v", err)
	}
	if noTags, err := engine.QueryTraces(t.Context(), QueryParams{TaggedServices: []string{}}); err != nil || len(noTags.Traces) != 0 {
		t.Fatalf("empty tagged service set = %+v, %v", noTags, err)
	}
}

func traceAcceptanceSpans() (ingest.Span, ingest.Span, ingest.Span) {
	rootStart := time.Date(2026, 11, 30, 23, 59, 59, 970_000_000, time.UTC)
	root := ingest.Span{
		TraceID: "trace-checkout", SpanID: "root", ServiceName: "checkout",
		Name: "POST /checkout", Kind: "SERVER", StartTime: rootStart,
		EndTime: rootStart.Add(120 * time.Millisecond), DurationMs: 120, StatusCode: "OK",
	}
	childA := ingest.Span{
		TraceID: root.TraceID, SpanID: "child-a", ParentSpanID: "root",
		ServiceName: "payments", Name: "payments.charge", Kind: "CLIENT",
		StartTime: rootStart.Add(40 * time.Millisecond),
		EndTime:   rootStart.Add(120 * time.Millisecond), DurationMs: 80, StatusCode: "OK",
	}
	childB := ingest.Span{
		TraceID: root.TraceID, SpanID: "child-b", ParentSpanID: "root",
		ServiceName: "payments", Name: "payments.charge", Kind: "CLIENT",
		StartTime: childA.StartTime,
		EndTime:   childA.StartTime.Add(50 * time.Millisecond), DurationMs: 50, StatusCode: "ERROR",
	}
	return root, childA, childB
}

func assertAcceptanceSummary(t *testing.T, page TraceSearchResult) {
	t.Helper()
	if len(page.Traces) != 1 || page.NextCursor != "" {
		t.Fatalf("trace page = %+v", page)
	}
	got := page.Traces[0]
	if got.TraceID != "trace-checkout" ||
		got.RootService != "checkout" ||
		got.RootOperation != "POST /checkout" ||
		got.RootCondition != TraceRootSingle ||
		got.SpanCount != 3 ||
		got.ServiceCount != 2 ||
		got.ErrorCount != 1 ||
		got.ElapsedMs != 120 ||
		!got.EndTime.Equal(got.StartTime.Add(120*time.Millisecond)) {
		t.Fatalf("acceptance summary = %+v", got)
	}
}

func spanIDs(spans []ingest.Span) []string {
	ids := make([]string, len(spans))
	for i := range spans {
		ids[i] = spans[i].SpanID
	}
	return ids
}

func explainSQL(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN trace query: %v", err)
	}
	defer func() { _ = rows.Close() }()

	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var plan strings.Builder
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		for i, value := range values {
			if value != nil {
				_, _ = fmt.Fprintf(&plan, "%s=%v ", columns[i], value)
			}
		}
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var summary strings.Builder
	for line := range strings.Lines(plan.String()) {
		trimmed := strings.TrimSpace(line)
		if !strings.Contains(trimmed, "start_time >=") &&
			!strings.Contains(trimmed, "start_time <=") &&
			!strings.Contains(trimmed, "service_name =") &&
			!strings.Contains(trimmed, "name =") {
			continue
		}
		if len(trimmed) > 500 {
			trimmed = trimmed[:500] + "..."
		}
		summary.WriteString(trimmed)
		summary.WriteByte('\n')
	}
	return strings.TrimSpace(summary.String())
}
