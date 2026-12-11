package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Instant is a point in time given as an RFC3339 string or Unix seconds
// (JSON string or number). It is kept as text until the window is resolved.
type Instant string

// UnmarshalJSON accepts a JSON string or a JSON number.
func (i *Instant) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case string(b) == "null":
		*i = ""
	case len(b) > 0 && b[0] == '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*i = Instant(strings.TrimSpace(s))
	default:
		var n json.Number
		if err := json.Unmarshal(b, &n); err != nil {
			return fmt.Errorf("expected an RFC3339 string or Unix seconds: %w", err)
		}
		*i = Instant(n.String())
	}
	return nil
}

var durationRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)(s|m|h|d|w)$`)

// parseSince parses "30m", "6h", "7d", "2w", "90s" (also Go durations).
func parseSince(s string) (time.Duration, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if m := durationRe.FindStringSubmatch(s); m != nil {
		n, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return 0, err
		}
		unit := map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
		d := time.Duration(n * float64(unit))
		if d <= 0 {
			return 0, fmt.Errorf("since %q must be positive", s)
		}
		return d, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid since %q: use a positive duration such as 30m, 6h or 7d", s)
	}
	return d, nil
}

func parseInstant(field string, v Instant) (time.Time, error) {
	s := strings.TrimSpace(string(v))
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	if sec, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(sec, 0).UTC(), nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		whole := math.Floor(f)
		return time.Unix(int64(whole), int64((f-whole)*1e9)).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid %s %q: expected an RFC3339 timestamp (UTC, e.g. 2026-12-11T05:00:00Z) or Unix seconds", field, s)
}

// Window is the effective UTC time window of a tool call.
type Window struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type resolvedWindow struct {
	Start, End time.Time
}

func (w resolvedWindow) window() *Window {
	return &Window{Start: formatTime(w.Start), End: formatTime(w.End)}
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// resolveWindow turns since|start|end into a bounded UTC window.
//
//	nothing            -> [now-DefaultWindow, now]
//	since              -> [now-since, now]
//	end [+ since]      -> [end-since (default DefaultWindow), end]
//	start [+ end]      -> [start, end or now]
//	since + start      -> error (ambiguous)
//
// A window longer than MaxWindow is an error, never silently clamped.
func (o Options) resolveWindow(since string, start, end Instant) (resolvedWindow, error) {
	now := o.now().UTC().Truncate(time.Second)
	var w resolvedWindow
	var err error
	if strings.TrimSpace(since) != "" && start != "" {
		return w, fmt.Errorf("since cannot be combined with start; give start (and optionally end) or since")
	}
	w.End = now
	if end != "" {
		if w.End, err = parseInstant("end", end); err != nil {
			return w, err
		}
	}
	switch {
	case start != "":
		if w.Start, err = parseInstant("start", start); err != nil {
			return w, err
		}
	case strings.TrimSpace(since) != "":
		d, err := parseSince(since)
		if err != nil {
			return w, err
		}
		w.Start = w.End.Add(-d)
	default:
		w.Start = w.End.Add(-o.DefaultWindow)
	}
	if !w.End.After(w.Start) {
		return w, fmt.Errorf("invalid time range: end (%s) must be after start (%s)", formatTime(w.End), formatTime(w.Start))
	}
	if w.End.Sub(w.Start) > o.MaxWindow {
		return w, fmt.Errorf("invalid time range: window of %s exceeds the maximum of %s; narrow it or page through several smaller windows", w.End.Sub(w.Start).Round(time.Second), o.MaxWindow)
	}
	return w, nil
}
