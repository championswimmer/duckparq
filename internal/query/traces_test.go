package query

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
)

const (
	queryTraceA = "0000000000000000000000000000000a"
	queryTraceB = "0000000000000000000000000000000b"
	queryTraceC = "0000000000000000000000000000000c"
	queryTraceD = "0000000000000000000000000000000d"
)

func TestAPITraceSearchAndPagination(t *testing.T) {
	engine := storage.NewMemoryStubEngine()
	api := NewAPI(engine, false, testRegistry(t))
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	api.nowFunc = func() time.Time { return now }
	at := now.Add(-time.Hour)

	spans := []ingest.Span{
		{TraceID: queryTraceB, SpanID: "b-root", ServiceName: "gateway", Name: "GET /b", StartTime: at, EndTime: at.Add(10 * time.Millisecond), DurationMs: 10, StatusCode: "OK"},
		{TraceID: queryTraceA, SpanID: "a-root", ServiceName: "checkout", Name: "POST /checkout", StartTime: at, EndTime: at.Add(100 * time.Millisecond), DurationMs: 100, StatusCode: "ERROR"},
		{TraceID: queryTraceA, SpanID: "a-child", ParentSpanID: "a-root", ServiceName: "payments", Name: "charge", StartTime: at.Add(10 * time.Millisecond), EndTime: at.Add(80 * time.Millisecond), DurationMs: 70, StatusCode: "OK"},
		{TraceID: queryTraceC, SpanID: "c-root", ServiceName: "gateway", Name: "GET /c", StartTime: at.Add(-time.Second), EndTime: at.Add(-900 * time.Millisecond), DurationMs: 100, StatusCode: "OK"},
		{TraceID: queryTraceD, SpanID: "d-root", ServiceName: "legacy", Name: "old", StartTime: now.Add(-25 * time.Hour), EndTime: now.Add(-25*time.Hour + time.Millisecond), DurationMs: 1, StatusCode: "OK"},
	}
	if err := engine.InsertSpans(t.Context(), spans); err != nil {
		t.Fatal(err)
	}

	t.Run("empty", func(t *testing.T) {
		rec := doQuery(t, api.HandleTraceSearch, "/api/v1/traces/search?service=missing")
		assertJSONStatus(t, rec, http.StatusOK)
		var out TraceSearchResponse
		mustUnmarshal(t, rec.Body.Bytes(), &out)
		if out.Traces == nil || len(out.Traces) != 0 || out.NextCursor != "" {
			t.Fatalf("empty search = %+v", out)
		}
	})

	t.Run("candidate and summary filters", func(t *testing.T) {
		putTags(t, api, "payments", map[string]string{"team": "money", "region": "eu"}, http.StatusNoContent)
		target := "/api/v1/traces/search?tag=team:money&tag=region:eu&service=payments&operation=charge&error=true&min_elapsed_ms=99&max_elapsed_ms=101"
		rec := doQuery(t, api.HandleTraceSearch, target)
		assertJSONStatus(t, rec, http.StatusOK)
		var out TraceSearchResponse
		mustUnmarshal(t, rec.Body.Bytes(), &out)
		if len(out.Traces) != 1 {
			t.Fatalf("filtered traces = %+v", out)
		}
		got := out.Traces[0]
		if got.TraceID != queryTraceA || got.RootService != "checkout" || got.SpanCount != 2 || got.ServiceCount != 2 || got.ErrorCount != 1 {
			t.Fatalf("filtered summary = %+v", got)
		}
	})

	t.Run("bounded default window", func(t *testing.T) {
		rec := doQuery(t, api.HandleTraceSearch, "/api/v1/traces/search")
		assertJSONStatus(t, rec, http.StatusOK)
		var out TraceSearchResponse
		mustUnmarshal(t, rec.Body.Bytes(), &out)
		if len(out.Traces) != 3 {
			t.Fatalf("default-window trace count = %d, want 3: %+v", len(out.Traces), out)
		}
		for _, trace := range out.Traces {
			if trace.TraceID == queryTraceD {
				t.Fatalf("default search included trace outside 24h window: %+v", out)
			}
		}
	})

	t.Run("equal start cursor pages", func(t *testing.T) {
		rangeQuery := "&start=" + at.Add(-time.Minute).Format(time.RFC3339Nano) + "&end=" + at.Add(time.Minute).Format(time.RFC3339Nano)
		var ids []string
		cursor := ""
		for page := 0; page < 3; page++ {
			target := "/api/v1/traces/search?limit=1" + rangeQuery
			if cursor != "" {
				target += "&cursor=" + cursor
			}
			rec := doQuery(t, api.HandleTraceSearch, target)
			assertJSONStatus(t, rec, http.StatusOK)
			var out TraceSearchResponse
			mustUnmarshal(t, rec.Body.Bytes(), &out)
			if len(out.Traces) != 1 {
				t.Fatalf("page %d = %+v", page, out)
			}
			ids = append(ids, out.Traces[0].TraceID)
			cursor = out.NextCursor
		}
		want := []string{queryTraceA, queryTraceB, queryTraceC}
		if fmt.Sprint(ids) != fmt.Sprint(want) {
			t.Fatalf("paged IDs = %v, want %v", ids, want)
		}
	})

	t.Run("malformed requests", func(t *testing.T) {
		invalid := []string{
			"/api/v1/traces/search?start=bad",
			"/api/v1/traces/search?start=" + now.Format(time.RFC3339) + "&end=" + now.Add(-time.Second).Format(time.RFC3339),
			"/api/v1/traces/search?start=" + now.Add(-TraceSearchMaxWindow-time.Second).Format(time.RFC3339) + "&end=" + now.Format(time.RFC3339),
			"/api/v1/traces/search?error=maybe",
			"/api/v1/traces/search?min_elapsed_ms=-1",
			"/api/v1/traces/search?min_elapsed_ms=2&max_elapsed_ms=1",
			"/api/v1/traces/search?limit=0",
			"/api/v1/traces/search?limit=201",
			"/api/v1/traces/search?cursor=not-a-cursor",
		}
		for _, target := range invalid {
			rec := doQuery(t, api.HandleTraceSearch, target)
			assertJSONStatus(t, rec, http.StatusBadRequest)
			assertErrorBody(t, rec)
		}
	})
}

func TestAPITraceDetail(t *testing.T) {
	engine := storage.NewMemoryStubEngine()
	api := NewAPI(engine, false, testRegistry(t))
	at := time.Now().UTC().Truncate(time.Microsecond)
	spans := []ingest.Span{
		{TraceID: queryTraceA, SpanID: "root", ServiceName: "frontend", Name: "checkout", StartTime: at, EndTime: at.Add(30 * time.Millisecond), DurationMs: 30},
		{TraceID: queryTraceA, SpanID: "child-a", ParentSpanID: "root", ServiceName: "orders", Name: "reserve", StartTime: at.Add(time.Millisecond), EndTime: at.Add(20 * time.Millisecond), DurationMs: 19},
		{
			TraceID: queryTraceA, SpanID: "child-b", ParentSpanID: "root", TraceState: "vendor=value",
			ServiceName: "payments", Name: "charge", Kind: "CLIENT",
			StartTime: at.Add(2 * time.Millisecond), EndTime: at.Add(25 * time.Millisecond), DurationMs: 23,
			StatusCode: "ERROR", StatusMessage: "declined", ScopeName: "payments-client", ScopeVersion: "1.2.3",
			Attributes: map[string]string{"http.status_code": "500"},
			Events: []ingest.SpanEvent{{
				Timestamp: at.Add(3 * time.Millisecond), Name: "exception", Attributes: map[string]string{"type": "declined"},
			}},
			Links: []ingest.SpanLink{{
				TraceID: queryTraceB, SpanID: "linked", TraceState: "linked=value", Attributes: map[string]string{"relationship": "follows"},
			}},
		},
	}
	if err := engine.InsertSpans(t.Context(), spans); err != nil {
		t.Fatal(err)
	}

	rec := doTraceDetail(t, api, strings.ToUpper(queryTraceA), "?limit=2&service=not-a-service")
	assertJSONStatus(t, rec, http.StatusOK)
	var out TraceDetailResponse
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	if out.TraceID != queryTraceA || out.Summary.TraceID != queryTraceA || out.Count != 2 || len(out.Spans) != 2 || !out.Truncated {
		t.Fatalf("limited detail = %+v", out)
	}
	if out.Summary.ServiceCount != 3 || out.Summary.ErrorCount != 1 {
		t.Fatalf("detail summary omitted retained services: %+v", out.Summary)
	}
	if len(out.Spans[0].Attributes) != 0 {
		t.Fatalf("unexpected first span attributes: %+v", out.Spans[0])
	}

	rec = doTraceDetail(t, api, queryTraceA, "")
	assertJSONStatus(t, rec, http.StatusOK)
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	detailedSpan := out.Spans[2]
	if out.Count != 3 || out.Truncated ||
		detailedSpan.ParentSpanID != "root" || detailedSpan.Kind != "CLIENT" ||
		detailedSpan.StatusMessage != "declined" || detailedSpan.Attributes["http.status_code"] != "500" ||
		detailedSpan.TraceState != "vendor=value" || detailedSpan.ScopeName != "payments-client" ||
		detailedSpan.ScopeVersion != "1.2.3" || len(detailedSpan.Events) != 1 ||
		detailedSpan.Events[0].Name != "exception" || len(detailedSpan.Links) != 1 ||
		detailedSpan.Links[0].TraceID != queryTraceB {
		t.Fatalf("full detail = %+v", out)
	}

	for _, id := range []string{"bad", strings.Repeat("z", 32), strings.Repeat("0", 32)} {
		rec := doTraceDetail(t, api, id, "")
		assertJSONStatus(t, rec, http.StatusBadRequest)
		assertErrorBody(t, rec)
	}
	rec = doTraceDetail(t, api, queryTraceB, "")
	assertJSONStatus(t, rec, http.StatusNotFound)
	assertErrorBody(t, rec)

	large := make([]ingest.Span, 1000)
	for i := range large {
		large[i] = ingest.Span{
			TraceID: queryTraceA, SpanID: fmt.Sprintf("extra-%04d", i), ParentSpanID: "root",
			ServiceName: "bulk", Name: "work", StartTime: at.Add(time.Duration(i+10) * time.Microsecond),
			EndTime: at.Add(time.Duration(i+11) * time.Microsecond), DurationMs: .001,
		}
	}
	if err := engine.InsertSpans(t.Context(), large); err != nil {
		t.Fatal(err)
	}
	rec = doTraceDetail(t, api, queryTraceA, "?limit=1000")
	assertJSONStatus(t, rec, http.StatusOK)
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	if out.Count != 1000 || !out.Truncated || out.Summary.SpanCount != 1003 {
		t.Fatalf("large detail truncation = count %d truncated %v summary %+v", out.Count, out.Truncated, out.Summary)
	}

	rec = doTraceDetail(t, api, queryTraceA, "?limit=1001")
	assertJSONStatus(t, rec, http.StatusBadRequest)
	assertErrorBody(t, rec)
}

func TestAPITraceDetailExpiredTraceIsNotFound(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: filepath.Join(dir, "catalog.ducklake"),
		DataPath:    filepath.Join(dir, "data"),
		Retention:   time.Hour,
		NowFunc:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	expired := now.Add(-2 * time.Hour)
	if err := engine.InsertSpans(t.Context(), []ingest.Span{{
		TraceID: queryTraceA, SpanID: "old", ServiceName: "legacy", Name: "old",
		StartTime: expired, EndTime: expired.Add(time.Millisecond), DurationMs: 1,
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.RunMaintenance(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	api := NewAPI(engine, false, testRegistry(t))
	rec := doTraceDetail(t, api, queryTraceA, "")
	assertJSONStatus(t, rec, http.StatusNotFound)
	assertErrorBody(t, rec)
}

func TestAPITraceRawEndpointPreserved(t *testing.T) {
	engine := storage.NewMemoryStubEngine()
	if err := engine.InsertSpans(t.Context(), []ingest.Span{{
		TraceID: "legacy-noncanonical", SpanID: "span", ServiceName: "svc", Name: "op",
		StartTime: time.Now(), EndTime: time.Now(), DurationMs: 1,
	}}); err != nil {
		t.Fatal(err)
	}
	api := NewAPI(engine, false, testRegistry(t))
	rec := doQuery(t, api.HandleTraces, "/api/v1/traces?trace_id=legacy-noncanonical&operation=op")
	assertJSONStatus(t, rec, http.StatusOK)
	var out map[string]json.RawMessage
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	if _, ok := out["spans"]; !ok {
		t.Fatalf("raw response missing spans: %s", rec.Body.String())
	}
	if string(out["count"]) != "1" {
		t.Fatalf("raw count = %s", out["count"])
	}
	if _, ok := out["traces"]; ok {
		t.Fatalf("raw response changed shape: %s", rec.Body.String())
	}
}

func doTraceDetail(t *testing.T, api *API, traceID, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/traces/"+traceID+query, nil)
	req.SetPathValue("trace_id", traceID)
	rec := httptest.NewRecorder()
	api.HandleTraceDetail(rec, req)
	return rec
}

func assertJSONStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, want, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
}

func assertErrorBody(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	var body map[string]string
	mustUnmarshal(t, rec.Body.Bytes(), &body)
	if strings.TrimSpace(body["error"]) == "" {
		t.Fatalf("missing error body: %s", rec.Body.String())
	}
}

// recordingTraceEngine records the bounds each trace read was given.
type recordingTraceEngine struct {
	storage.Engine
	details   []storage.TraceDetailParams
	summaries []storage.QueryParams
}

func (e *recordingTraceEngine) QueryTrace(ctx context.Context, params storage.TraceDetailParams) (storage.TraceDetailResult, error) {
	e.details = append(e.details, params)
	return e.Engine.QueryTrace(ctx, params)
}

func (e *recordingTraceEngine) QueryTraces(ctx context.Context, params storage.QueryParams) (storage.TraceSearchResult, error) {
	e.summaries = append(e.summaries, params)
	return e.Engine.QueryTraces(ctx, params)
}

func TestAPITraceDetailReadsAreTimeBounded(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	pad := storage.TraceSpanWindowPadding
	recent := now.Add(-2 * time.Hour)
	old := now.AddDate(0, 0, -5)
	setup := func(t *testing.T) (*API, *recordingTraceEngine) {
		t.Helper()
		mem := storage.NewMemoryStubEngine()
		if err := mem.InsertSpans(t.Context(), []ingest.Span{
			{TraceID: queryTraceA, SpanID: "a-root", ServiceName: "api", Name: "GET", StartTime: recent, EndTime: recent.Add(20 * time.Millisecond)},
			{TraceID: queryTraceA, SpanID: "a-child", ParentSpanID: "a-root", ServiceName: "db", Name: "q", StartTime: recent.Add(time.Millisecond), EndTime: recent.Add(5 * time.Millisecond)},
			{TraceID: queryTraceB, SpanID: "b-root", ServiceName: "api", Name: "GET", StartTime: old, EndTime: old.Add(time.Millisecond)},
		}); err != nil {
			t.Fatal(err)
		}
		engine := &recordingTraceEngine{Engine: mem}
		api := NewAPI(engine, false, testRegistry(t))
		api.nowFunc = func() time.Time { return now }
		return api, engine
	}
	detail := func(t *testing.T, api *API, traceID, query string) TraceDetailResponse {
		t.Helper()
		rec := doTraceDetail(t, api, traceID, query)
		assertJSONStatus(t, rec, http.StatusOK)
		var out TraceDetailResponse
		mustUnmarshal(t, rec.Body.Bytes(), &out)
		return out
	}

	t.Run("hint", func(t *testing.T) {
		api, engine := setup(t)
		out := detail(t, api, queryTraceA, "?start="+recent.Format(time.RFC3339Nano))
		if out.Count != 2 || out.Summary.SpanCount != 2 || out.Summary.ServiceCount != 2 {
			t.Fatalf("detail = %+v", out)
		}
		if len(engine.details) != 1 || !engine.details[0].Start.Equal(recent.Add(-pad)) || !engine.details[0].End.Equal(recent.Add(pad)) {
			t.Fatalf("detail reads = %+v, want one read of hint ± padding", engine.details)
		}
		if len(engine.summaries) != 1 || !engine.summaries[0].Start.Equal(recent) || !engine.summaries[0].End.Equal(recent.Add(time.Millisecond)) {
			t.Fatalf("summary read = %+v, want bounded by the trace's spans", engine.summaries)
		}
	})
	t.Run("no hint reads recent window first", func(t *testing.T) {
		api, engine := setup(t)
		if out := detail(t, api, queryTraceA, ""); out.Count != 2 {
			t.Fatalf("detail = %+v", out)
		}
		if len(engine.details) != 1 || !engine.details[0].Start.Equal(now.Add(-TraceDetailRecentWindow-pad)) || !engine.details[0].End.Equal(now.Add(pad)) {
			t.Fatalf("detail reads = %+v, want one read of the recent window", engine.details)
		}
	})
	t.Run("old trace falls back to all data", func(t *testing.T) {
		api, engine := setup(t)
		if out := detail(t, api, queryTraceB, ""); out.Count != 1 || out.Summary.SpanCount != 1 {
			t.Fatalf("detail = %+v", out)
		}
		if len(engine.details) != 2 || !engine.details[1].Start.IsZero() || !engine.details[1].End.IsZero() {
			t.Fatalf("detail reads = %+v, want recent window then unbounded", engine.details)
		}
	})
	t.Run("wrong hint falls back", func(t *testing.T) {
		api, engine := setup(t)
		if out := detail(t, api, queryTraceB, "?start="+recent.Format(time.RFC3339)); out.Count != 1 {
			t.Fatalf("detail = %+v", out)
		}
		if len(engine.details) != 2 {
			t.Fatalf("detail reads = %+v, want hint then unbounded", engine.details)
		}
	})
	t.Run("invalid hints", func(t *testing.T) {
		api, _ := setup(t)
		for _, query := range []string{"?start=yesterday", "?end=nope", "?start=2026-12-11T12:00:00Z&end=2026-12-11T11:00:00Z"} {
			rec := doTraceDetail(t, api, queryTraceA, query)
			assertJSONStatus(t, rec, http.StatusBadRequest)
		}
	})
}
