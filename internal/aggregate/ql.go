package aggregate

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type qlTokenKind int

const (
	qlEOF qlTokenKind = iota
	qlWord
	qlString
	qlLBrace
	qlRBrace
	qlPipe
	qlComma
	qlEq
	qlLParen
	qlRParen
)

type qlToken struct {
	kind  qlTokenKind
	text  string
	start int
}

func lexQL(input string) ([]qlToken, error) {
	var tokens []qlToken
	for i := 0; i < len(input); {
		r, w := utf8.DecodeRuneInString(input[i:])
		if unicode.IsSpace(r) {
			i += w
			continue
		}
		switch r {
		case '{':
			tokens = append(tokens, qlToken{kind: qlLBrace, text: "{", start: i})
			i++
		case '}':
			tokens = append(tokens, qlToken{kind: qlRBrace, text: "}", start: i})
			i++
		case '|':
			tokens = append(tokens, qlToken{kind: qlPipe, text: "|", start: i})
			i++
		case ',':
			tokens = append(tokens, qlToken{kind: qlComma, text: ",", start: i})
			i++
		case '=':
			tokens = append(tokens, qlToken{kind: qlEq, text: "=", start: i})
			i++
		case '(':
			tokens = append(tokens, qlToken{kind: qlLParen, text: "(", start: i})
			i++
		case ')':
			tokens = append(tokens, qlToken{kind: qlRParen, text: ")", start: i})
			i++
		case '"', '\'':
			val, next, err := scanQLString(input, i, byte(r))
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, qlToken{kind: qlString, text: val, start: i})
			i = next
		default:
			start := i
			for i < len(input) {
				cr, cw := utf8.DecodeRuneInString(input[i:])
				if unicode.IsSpace(cr) || isQLPunct(cr) || cr == '"' || cr == '\'' {
					break
				}
				i += cw
			}
			tokens = append(tokens, qlToken{kind: qlWord, text: input[start:i], start: start})
		}
	}
	tokens = append(tokens, qlToken{kind: qlEOF, start: len(input)})
	return tokens, nil
}

func isQLPunct(r rune) bool {
	switch r {
	case '{', '}', '|', ',', '=', '(', ')':
		return true
	default:
		return false
	}
}

func scanQLString(input string, start int, quote byte) (string, int, error) {
	var b strings.Builder
	i := start + 1
	for i < len(input) {
		ch := input[i]
		if ch == quote {
			return b.String(), i + 1, nil
		}
		if ch == '\\' {
			i++
			if i >= len(input) {
				return "", 0, fmt.Errorf("unterminated escape sequence at column %d", start+1)
			}
			switch input[i] {
			case '\\', '"', '\'':
				b.WriteByte(input[i])
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				return "", 0, fmt.Errorf("invalid escape sequence \\%c at column %d", input[i], i)
			}
			i++
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return "", 0, fmt.Errorf("unterminated string starting at column %d", start+1)
}

func parseSignalKeyword(word string) (string, bool) {
	switch strings.ToLower(word) {
	case "metric", "metrics":
		return "metrics", true
	case "span", "spans":
		return "spans", true
	case "log", "logs":
		return "logs", true
	default:
		return "", false
	}
}

func isReservedFilterKey(key string) bool {
	lower := strings.ToLower(key)
	if strings.HasPrefix(lower, "tag:") || strings.HasPrefix(lower, "attr:") {
		return true
	}
	switch lower {
	case "service", "service_name", "type", "metric_type", "unit", "metric_unit",
		"temporality", "aggregation_temporality", "monotonic":
		return true
	default:
		return false
	}
}

// ParseQuery parses a RailQL-style widget query string into an unvalidated Spec.
func ParseQuery(input string) (Spec, error) {
	var s Spec
	tokens, err := lexQL(input)
	if err != nil {
		return s, err
	}
	pos := 0
	peek := func() qlToken { return tokens[pos] }
	next := func() qlToken {
		t := tokens[pos]
		if pos < len(tokens)-1 {
			pos++
		}
		return t
	}

	s.Signal = "metrics"
	first := peek()
	if first.kind == qlEOF {
		return s, errors.New("query cannot be empty")
	}
	if first.kind == qlWord {
		if sig, ok := parseSignalKeyword(first.text); ok {
			second := tokens[pos+1]
			if second.kind == qlWord || second.kind == qlString {
				s.Signal = sig
				next()
			}
		}
	}

	nameTok := next()
	if nameTok.kind != qlWord && nameTok.kind != qlString {
		return s, fmt.Errorf("expected metric or telemetry name at column %d", nameTok.start+1)
	}
	if nameTok.text == "" {
		return s, errors.New("telemetry name cannot be empty")
	}
	s.Name = nameTok.text

	if peek().kind == qlLBrace {
		if err := parseQLFilters(&s, tokens, &pos); err != nil {
			return s, err
		}
	}

	if peek().kind == qlPipe {
		next()
		if err := parseQLPipeline(&s, tokens, &pos); err != nil {
			return s, err
		}
	} else {
		if s.Signal == "logs" {
			s.Agg = "count"
		} else {
			s.Agg = "avg"
		}
	}

	if peek().kind != qlEOF {
		t := peek()
		return s, fmt.Errorf("unexpected token %q at column %d", t.text, t.start+1)
	}
	return s, nil
}

func parseQLFilters(s *Spec, tokens []qlToken, pos *int) error {
	*pos++ // consume '{'
	var (
		seenService     bool
		seenType        bool
		seenUnit        bool
		seenTemporality bool
		seenMonotonic   bool
	)
	expectFilter := false
	for {
		tok := tokens[*pos]
		if tok.kind == qlEOF {
			return errors.New("unterminated '{' in filter block")
		}
		if tok.kind == qlRBrace {
			if expectFilter {
				// Trailing comma before '}' is allowed.
			}
			*pos++
			return nil
		}
		expectFilter = false
		if tok.kind != qlWord && tok.kind != qlString {
			return fmt.Errorf("expected filter key at column %d", tok.start+1)
		}
		*pos++
		eqTok := tokens[*pos]
		if eqTok.kind != qlEq {
			return fmt.Errorf("expected '=' after filter key %q at column %d", tok.text, eqTok.start+1)
		}
		*pos++
		valTok := tokens[*pos]
		if valTok.kind != qlWord && valTok.kind != qlString {
			return fmt.Errorf("expected filter value for %q at column %d", tok.text, valTok.start+1)
		}
		*pos++

		key := tok.text
		val := valTok.text
		lower := strings.ToLower(key)
		switch {
		case tok.kind == qlWord && strings.HasPrefix(lower, "tag:"):
			axis := strings.TrimSpace(key[4:])
			if axis == "" {
				return fmt.Errorf("tag filter requires an axis after 'tag:' at column %d", tok.start+1)
			}
			if s.Tags == nil {
				s.Tags = map[string]string{}
			}
			normAxis := strings.ToLower(axis)
			if _, exists := s.Tags[normAxis]; exists {
				return fmt.Errorf("duplicate tag axis %q in query", normAxis)
			}
			s.Tags[normAxis] = val
		case tok.kind == qlWord && strings.HasPrefix(lower, "attr:"):
			attrKey := key[5:]
			if attrKey == "" {
				return fmt.Errorf("attribute filter requires a key after 'attr:' at column %d", tok.start+1)
			}
			v := val
			s.Filters = append(s.Filters, Filter{Key: attrKey, Eq: &v})
		case tok.kind == qlWord && (lower == "service" || lower == "service_name"):
			if seenService {
				return errors.New("duplicate service filter in query")
			}
			seenService = true
			s.Service = val
		case tok.kind == qlWord && (lower == "type" || lower == "metric_type"):
			if seenType {
				return errors.New("duplicate metric type filter in query")
			}
			seenType = true
			s.MetricType = val
		case tok.kind == qlWord && (lower == "unit" || lower == "metric_unit"):
			if seenUnit {
				return errors.New("duplicate unit filter in query")
			}
			seenUnit = true
			v := val
			s.Unit = &v
		case tok.kind == qlWord && (lower == "temporality" || lower == "aggregation_temporality"):
			if seenTemporality {
				return errors.New("duplicate temporality filter in query")
			}
			seenTemporality = true
			s.AggregationTemporality = val
		case tok.kind == qlWord && lower == "monotonic":
			if seenMonotonic {
				return errors.New("duplicate monotonic filter in query")
			}
			seenMonotonic = true
			switch strings.ToLower(val) {
			case "true":
				b := true
				s.Monotonic = &b
			case "false":
				b := false
				s.Monotonic = &b
			default:
				return fmt.Errorf("monotonic must be true or false, got %q", val)
			}
		default:
			v := val
			s.Filters = append(s.Filters, Filter{Key: key, Eq: &v})
		}

		if tokens[*pos].kind == qlComma {
			*pos++
			expectFilter = true
			if tokens[*pos].kind == qlComma {
				return fmt.Errorf("unexpected ',' at column %d", tokens[*pos].start+1)
			}
		}
	}
}

func parseQLPipeline(s *Spec, tokens []qlToken, pos *int) error {
	verbTok := tokens[*pos]
	if verbTok.kind != qlWord {
		return fmt.Errorf("expected aggregation or metric operation after '|' at column %d", verbTok.start+1)
	}
	*pos++
	verb := strings.ToLower(verbTok.text)
	switch verb {
	case "avg", "sum", "min", "max", "count", "rate":
		s.Agg = verb
	case "p50", "p95", "p99":
		if s.Signal == "metrics" {
			s.Operation = "histogram_" + verb
		} else {
			s.Agg = verb
		}
	case "gauge_level", "delta_total", "cumulative_increase", "throughput",
		"observation_count", "weighted_mean", "histogram_p50", "histogram_p95", "histogram_p99":
		s.Operation = verb
	default:
		return fmt.Errorf("unknown aggregation or operation %q (expected avg, sum, min, max, count, rate, p50, p95, p99, gauge_level, delta_total, cumulative_increase, throughput, observation_count, weighted_mean, histogram_p50, histogram_p95, or histogram_p99)", verbTok.text)
	}

	if tokens[*pos].kind == qlWord && strings.EqualFold(tokens[*pos].text, "by") {
		*pos++
		paren := false
		if tokens[*pos].kind == qlLParen {
			paren = true
			*pos++
		}
		grpTok := tokens[*pos]
		if grpTok.kind != qlWord && grpTok.kind != qlString {
			return fmt.Errorf("expected grouping field after 'by' at column %d", grpTok.start+1)
		}
		*pos++
		raw := grpTok.text
		lower := strings.ToLower(raw)
		switch {
		case grpTok.kind == qlWord && (lower == "service" || lower == "service_name"):
			s.GroupBy = "service_name"
		case grpTok.kind == qlWord && strings.HasPrefix(lower, "tag:"):
			axis := strings.TrimSpace(raw[4:])
			if axis == "" {
				return fmt.Errorf("grouping tag requires an axis after 'tag:' at column %d", grpTok.start+1)
			}
			s.GroupBy = "tag:" + axis
		case grpTok.kind == qlWord && strings.HasPrefix(lower, "attr:"):
			attrKey := raw[5:]
			if attrKey == "" {
				return fmt.Errorf("grouping attribute requires a key after 'attr:' at column %d", grpTok.start+1)
			}
			s.GroupBy = attrKey
		default:
			s.GroupBy = raw
		}
		if paren {
			if tokens[*pos].kind != qlRParen {
				return fmt.Errorf("expected ')' after grouping field at column %d", tokens[*pos].start+1)
			}
			*pos++
		}
	}
	return nil
}

// FormatQuery serializes a Spec into canonical RailQL-style query text.
func FormatQuery(s Spec) string {
	var b strings.Builder
	signal := s.Signal
	if signal == "" {
		signal = "metrics"
	}
	switch signal {
	case "spans":
		b.WriteString("spans ")
	case "logs":
		b.WriteString("logs ")
	default:
		if _, isKw := parseSignalKeyword(s.Name); isKw {
			b.WriteString("metric ")
		}
	}
	b.WriteString(formatQLValue(s.Name, false))

	var filters []string
	if s.Service != "" {
		filters = append(filters, "service="+formatQLValue(s.Service, false))
	}
	if len(s.Tags) > 0 {
		axes := make([]string, 0, len(s.Tags))
		for axis := range s.Tags {
			axes = append(axes, axis)
		}
		slices.Sort(axes)
		for _, axis := range axes {
			filters = append(filters, "tag:"+axis+"="+formatQLValue(s.Tags[axis], true))
		}
	}
	metricType := s.MetricType
	if metricType == "" {
		metricType = s.Type
	}
	if metricType != "" {
		filters = append(filters, "type="+formatQLValue(metricType, false))
	}
	temporality := s.AggregationTemporality
	if temporality == "" {
		temporality = s.Temporality
	}
	if temporality != "" {
		filters = append(filters, "temporality="+formatQLValue(temporality, false))
	}
	unit := s.Unit
	if unit == nil {
		unit = s.MetricUnit
	}
	if unit != nil {
		filters = append(filters, "unit="+formatQLValue(*unit, true))
	}
	if s.Monotonic != nil {
		filters = append(filters, "monotonic="+strconv.FormatBool(*s.Monotonic))
	}
	for _, f := range s.Filters {
		key := f.Key
		if isReservedFilterKey(key) {
			key = "attr:" + key
		} else {
			key = formatQLValue(key, false)
		}
		val := ""
		if f.Eq != nil {
			val = *f.Eq
		}
		filters = append(filters, key+"="+formatQLValue(val, true))
	}
	if len(filters) > 0 {
		b.WriteByte('{')
		b.WriteString(strings.Join(filters, ", "))
		b.WriteByte('}')
	}

	verb := s.Operation
	if verb == "" {
		verb = s.Agg
	}
	if verb != "" {
		b.WriteString(" | ")
		b.WriteString(verb)
		if s.GroupBy != "" {
			b.WriteString(" by ")
			switch {
			case s.GroupBy == "service_name":
				b.WriteString("service")
			case strings.HasPrefix(s.GroupBy, "tag:"):
				b.WriteString(s.GroupBy)
			case strings.EqualFold(s.GroupBy, "service") || strings.HasPrefix(strings.ToLower(s.GroupBy), "attr:"):
				b.WriteString("attr:")
				b.WriteString(formatQLValue(s.GroupBy, false))
			default:
				b.WriteString(formatQLValue(s.GroupBy, false))
			}
		}
	}
	return b.String()
}

func formatQLValue(v string, quoteEmpty bool) string {
	if v == "" {
		if quoteEmpty {
			return `""`
		}
		return `""`
	}
	needsQuote := false
	for _, r := range v {
		if unicode.IsSpace(r) || isQLPunct(r) || r == '"' || r == '\'' || r == '\\' {
			needsQuote = true
			break
		}
	}
	if !needsQuote {
		return v
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '\\', '"':
			b.WriteByte('\\')
			b.WriteByte(v[i])
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(v[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}
