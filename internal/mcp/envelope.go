package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Error kinds reported in a failed tool result.
const (
	KindAuth         = "auth"
	KindForbidden    = "forbidden"
	KindInvalidQuery = "invalid_query"
	KindNotFound     = "not_found"
	KindUnavailable  = "unavailable"
	KindRateLimited  = "rate_limited"
	KindTooLarge     = "too_large"
)

// Envelope is the successful tool result, serialized as JSON both in
// content[0].text and in structuredContent.
type Envelope struct {
	OK         bool            `json:"ok"`
	Window     *Window         `json:"window,omitempty"`
	Count      *int            `json:"count,omitempty"`
	Empty      *bool           `json:"empty,omitempty"`
	Truncated  bool            `json:"truncated"`
	NextCursor string          `json:"next_cursor,omitempty"`
	Next       string          `json:"next,omitempty"`
	Unit       string          `json:"unit,omitempty"`
	Data       json.RawMessage `json:"data"`
}

// ErrorBody describes a failed tool call.
type ErrorBody struct {
	Kind    string `json:"kind"`
	Status  int    `json:"status,omitempty"`
	Message string `json:"message"`
}

// ErrorEnvelope is the failed tool result (returned with isError=true).
type ErrorEnvelope struct {
	OK    bool      `json:"ok"`
	Error ErrorBody `json:"error"`
}

// shape tells the envelope builder how to read a REST payload.
type shape struct {
	tool string
	// primary is the top-level key whose array (or object) holds the records.
	// "" means the payload has no record list (e.g. instance status);
	// "query" auto-detects series/rows/single for POST /api/v1/query.
	primary string
	// secondary arrays are trimmed in lockstep with primary.
	secondary []string
	// hasLimit is true when the tool has a `limit` argument usable to page.
	hasLimit bool
	// windowed tools bind cursors to the window; the next hint repeats it.
	windowed bool
	// restTruncated explains a payload whose own "truncated" flag is true.
	restTruncated string
}

func marshalNoEscape(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return []byte(`{"ok":false,"error":{"kind":"unavailable","message":"failed to encode result"}}`)
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func result(isError bool, payload any) *sdk.CallToolResult {
	b := marshalNoEscape(payload)
	return &sdk.CallToolResult{
		IsError:           isError,
		Content:           []sdk.Content{&sdk.TextContent{Text: string(b)}},
		StructuredContent: json.RawMessage(b),
	}
}

func failure(kind string, status int, msg string) *sdk.CallToolResult {
	return result(true, ErrorEnvelope{Error: ErrorBody{Kind: kind, Status: status, Message: msg}})
}

func invalidQuery(err error) *sdk.CallToolResult {
	return failure(KindInvalidQuery, 0, err.Error())
}

// restMessage extracts the human text of a REST error body.
func restMessage(body []byte) string {
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil {
		if e.Message != "" {
			return e.Message
		}
		if e.Error != "" {
			return e.Error
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

// mapStatus converts a non-2xx REST response into a tool failure.
func mapStatus(status int, body []byte) *sdk.CallToolResult {
	msg := restMessage(body)
	if msg == "" {
		msg = http.StatusText(status)
	}
	switch {
	case status == http.StatusUnauthorized:
		return failure(KindAuth, status, "authentication failed: "+msg+". The agent key is missing, malformed, revoked, or not an agent key (ingest keys cannot read).")
	case status == http.StatusForbidden:
		return failure(KindForbidden, status, "forbidden: "+msg)
	case status == http.StatusNotFound:
		return failure(KindNotFound, status, msg+" (not found is different from empty: the record may be outside retention, or not flushed yet; logs and traces become visible only after the ingest flush interval, default 1m)")
	case status == http.StatusGatewayTimeout:
		return failure(KindUnavailable, status, msg+" (the query timed out: narrow the time window, add filters, or lower the limit)")
	case status == http.StatusTooManyRequests:
		return failure(KindRateLimited, status, msg+" (retry later with backoff)")
	case status == http.StatusRequestEntityTooLarge:
		return failure(KindTooLarge, status, msg)
	case status == http.StatusBadRequest, status == http.StatusUnprocessableEntity:
		return failure(KindInvalidQuery, status, msg)
	case status >= 400 && status < 500:
		return failure(KindInvalidQuery, status, msg)
	default:
		return failure(KindUnavailable, status, fmt.Sprintf("duckparq returned HTTP %d: %s", status, msg))
	}
}

// mapTransportError converts a backend error into a tool failure.
func mapTransportError(err error) *sdk.CallToolResult {
	switch {
	case errors.Is(err, ErrResponseTooLarge):
		return failure(KindTooLarge, 0, "duckparq response is too large to process; narrow the time window or add filters")
	case errors.Is(err, context.DeadlineExceeded):
		return failure(KindUnavailable, 0, "request to duckparq timed out; narrow the time window or add filters")
	case errors.Is(err, context.Canceled):
		return failure(KindUnavailable, 0, "request was cancelled")
	default:
		return failure(KindUnavailable, 0, "cannot reach duckparq: "+err.Error())
	}
}

type payload struct {
	obj  map[string]json.RawMessage
	keys []string // primary + secondary keys that are arrays, in trim order
	arrs map[string][]json.RawMessage
	n    int // length of primary array (-1 when there is none)
}

func isNull(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || string(t) == "null"
}

// buildSuccess wraps a 2xx REST body into the envelope, trimming it to the cap.
func (o Options) buildSuccess(sh shape, win *resolvedWindow, body []byte) *sdk.CallToolResult {
	body = bytes.TrimSpace(body)
	if !json.Valid(body) {
		return failure(KindUnavailable, 0, "duckparq returned a non-JSON response")
	}
	env := Envelope{OK: true}
	if win != nil {
		env.Window = win.window()
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		// Not an object: pass through untouched.
		env.Data = body
		if len(body) > o.MaxResponseBytes {
			return failure(KindTooLarge, 0, fmt.Sprintf("response (%d bytes) exceeds the %d byte cap; narrow the request", len(body), o.MaxResponseBytes))
		}
		return result(false, env)
	}

	primary := sh.primary
	if primary == "query" {
		primary = detectQueryKey(obj)
	}
	p := &payload{obj: obj, arrs: map[string][]json.RawMessage{}, n: -1}
	if primary != "" {
		if raw, ok := obj[primary]; ok {
			var arr []json.RawMessage
			if json.Unmarshal(raw, &arr) == nil {
				p.arrs[primary] = arr
				p.keys = append(p.keys, primary)
				p.n = len(arr)
				for _, k := range sh.secondary {
					var sec []json.RawMessage
					if r2, ok := obj[k]; ok && json.Unmarshal(r2, &sec) == nil && len(sec) == len(arr) {
						p.arrs[k] = sec
						p.keys = append(p.keys, k)
					}
				}
			} else {
				var m map[string]json.RawMessage
				if json.Unmarshal(raw, &m) == nil {
					p.n = len(m)
				}
			}
		}
	}
	switch {
	case sh.primary == "query" && primary == "":
		// single value: one record unless value and previous are both null.
		c, e := 1, isNull(obj["value"]) && isNull(obj["previous"])
		if e {
			c = 0
		}
		env.Count, env.Empty = &c, &e
	case p.n >= 0:
		c, e := p.n, p.n == 0
		env.Count, env.Empty = &c, &e
	}
	if raw, ok := obj["truncated"]; ok {
		var t bool
		if json.Unmarshal(raw, &t) == nil {
			env.Truncated = t
		}
	}
	if raw, ok := obj["next_cursor"]; ok {
		var c string
		if json.Unmarshal(raw, &c) == nil {
			env.NextCursor = c
		}
	}
	if raw, ok := obj["unit"]; ok {
		var u string
		if json.Unmarshal(raw, &u) == nil {
			env.Unit = u
		}
	}
	return o.finish(env, sh, p)
}

func detectQueryKey(obj map[string]json.RawMessage) string {
	if _, ok := obj["series"]; ok {
		return "series"
	}
	if _, ok := obj["rows"]; ok {
		return "rows"
	}
	return ""
}

// render serializes data with arrays cut to n records (n<0: untouched).
func (p *payload) render(n int) json.RawMessage {
	out := make(map[string]json.RawMessage, len(p.obj))
	for k, v := range p.obj {
		out[k] = v
	}
	if n >= 0 && n < p.n {
		for k, arr := range p.arrs {
			b, _ := json.Marshal(arr[:n])
			out[k] = b
		}
		if _, ok := out["count"]; ok {
			out["count"] = json.RawMessage(fmt.Sprint(n))
		}
		if _, ok := out["truncated"]; ok {
			out["truncated"] = json.RawMessage("true")
		}
		delete(out, "next_cursor")
	}
	return marshalNoEscape(out)
}

func (o Options) finish(env Envelope, sh shape, p *payload) *sdk.CallToolResult {
	hint := func(trimmed bool, kept int) string { return o.nextHint(sh, env, p, trimmed, kept) }

	env.Data = p.render(-1)
	if env.Truncated && sh.restTruncated != "" {
		env.Next = sh.restTruncated
	}
	if env.NextCursor != "" {
		env.Next = hint(false, p.n)
	}
	if size := len(marshalNoEscape(env)); size <= o.MaxResponseBytes {
		return result(false, env)
	}

	// Trim trailing records until the serialized envelope fits.
	if p.n < 1 {
		return failure(KindTooLarge, 0, fmt.Sprintf("response exceeds the %d byte cap and cannot be trimmed; narrow the request (shorter window, more filters)", o.MaxResponseBytes))
	}
	fits := func(n int) (Envelope, bool) {
		e := env
		e.Data = p.render(n)
		c := n
		if e.Count != nil {
			e.Count = &c
		}
		e.Truncated = true
		e.NextCursor = ""
		e.Next = hint(true, n)
		return e, len(marshalNoEscape(e)) <= o.MaxResponseBytes
	}
	lo, hi, best := 1, p.n-1, 0 // largest n in [1,p.n-1] that fits
	for lo <= hi {
		mid := (lo + hi) / 2
		if _, ok := fits(mid); ok {
			best, lo = mid, mid+1
		} else {
			hi = mid - 1
		}
	}
	if best == 0 {
		return failure(KindTooLarge, 0, fmt.Sprintf("a single record exceeds the %d byte cap; narrow the request or fetch it with a more specific tool", o.MaxResponseBytes))
	}
	e, _ := fits(best)
	return result(false, e)
}

// nextHint tells the agent how to continue.
func (o Options) nextHint(sh shape, env Envelope, p *payload, trimmed bool, kept int) string {
	win := ""
	if sh.windowed && env.Window != nil {
		win = fmt.Sprintf(" and the same start=%q end=%q (the cursor is bound to this exact window)", env.Window.Start, env.Window.End)
	}
	if trimmed {
		s := fmt.Sprintf("Response trimmed to %d of %d records to fit the %d byte cap (truncated=true); the dropped records are NOT reachable through a cursor. ", kept, p.n, o.MaxResponseBytes)
		if sh.hasLimit {
			s += fmt.Sprintf("Repeat the same call with limit=%d or lower%s", max(kept, 1), win)
			if env.NextCursor != "" {
				s += ", then follow next_cursor"
			}
			return s + ", or narrow the filters / time window."
		}
		return s + "Narrow the filters, shorten the time window or reduce group_by cardinality."
	}
	if env.NextCursor != "" {
		return fmt.Sprintf("More results are available: call %s again with cursor=%q%s and identical filters. Stop when next_cursor is absent.", sh.tool, env.NextCursor, win)
	}
	return ""
}
