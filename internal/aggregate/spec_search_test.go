package aggregate

import (
	"slices"
	"strings"
	"testing"
)

func TestSearchTokens(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     string
		want    []string
		wantErr bool
	}{
		{name: "empty", raw: ""},
		{name: "whitespace only", raw: " \t\n 　 "},
		{name: "single", raw: "http", want: []string{"http"}},
		{name: "case folding", raw: "HTTP Req", want: []string{"http", "req"}},
		{name: "whitespace runs and unicode space", raw: "  http \t\n request 　count  ", want: []string{"http", "request", "count"}},
		{name: "dedupe keeps first order", raw: "b a B a c", want: []string{"b", "a", "c"}},
		{name: "punctuation is not split", raw: "server.req a_b c-d e/f g:h", want: []string{"server.req", "a_b", "c-d", "e/f", "g:h"}},
		{name: "percent and underscore are literal", raw: "100%", want: nil, wantErr: true},
		{name: "eight tokens", raw: "a b c d e f g h", want: []string{"a", "b", "c", "d", "e", "f", "g", "h"}},
		{name: "eight unique after dedupe", raw: "a b c d e f g h a b", want: []string{"a", "b", "c", "d", "e", "f", "g", "h"}},
		{name: "nine tokens", raw: "a b c d e f g h i", wantErr: true},
		{name: "exactly 512 bytes", raw: strings.Repeat("a", 512), want: []string{strings.Repeat("a", 512)}},
		{name: "over 512 bytes", raw: strings.Repeat("a", 513), wantErr: true},
		{name: "over 512 bytes of padding", raw: strings.Repeat(" ", 513), wantErr: true},
		{name: "invalid character", raw: "http $bad", wantErr: true},
		{name: "non ascii", raw: "café", wantErr: true},
		{name: "sql comment", raw: "a--b", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SearchTokens(tc.raw)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("tokens = %q, want %q", got, tc.want)
			}
		})
	}
}
