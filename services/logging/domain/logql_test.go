package domain

import (
	"strings"
	"testing"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

func TestParseQuery(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		query    string
		matchers int
		filters  int
		bucket   bool
	}{
		{"bucket only", `{__bucket__="sp_postgres"}`, 1, 0, true},
		{"with filters", `{__bucket__="sp_postgres"} |= "ERROR" != "debug" |~ "a.c" !~ "x+"`, 1, 4, true},
		{"label matchers", `{__bucket__="default", container=~"api|web", level!="debug", app!~"x.*"}`, 4, 0, true},
		{"raw strings and trailing comma", "{__bucket__=`default`,} |= `a\"b`", 1, 1, true},
		{"escapes", `{__bucket__="default"} |= "a\tb\"c"`, 1, 1, true},
		{"no bucket still parses", `{app="x"}`, 1, 0, false},
		{"spaces", "  { __bucket__ = \"default\" }   |=   \"x\"  ", 1, 1, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			q, err := ParseQuery(tc.query)
			if err != nil {
				t.Fatalf("ParseQuery(%q): %v", tc.query, err)
			}
			if len(q.Matchers) != tc.matchers || len(q.Filters) != tc.filters || q.HasBucket() != tc.bucket {
				t.Fatalf("got %d matchers, %d filters, bucket=%v", len(q.Matchers), len(q.Filters), q.HasBucket())
			}
		})
	}
}

func TestParseQueryRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, query, want string
	}{
		{"empty", ``, "empty query"},
		{"metric query", `rate({__bucket__="default"}[5m])`, "unsupported expression"},
		{"aggregation", `sum by (app) (count_over_time({__bucket__="default"}[1m]))`, "unsupported expression"},
		{"json parser", `{__bucket__="default"} | json`, "unsupported pipeline stage"},
		{"logfmt", `{__bucket__="default"} |= "x" | logfmt | level="error"`, "unsupported pipeline stage"},
		{"line_format", `{__bucket__="default"} | line_format "{{.x}}"`, "unsupported pipeline stage"},
		{"range suffix", `{__bucket__="default"}[5m]`, "unsupported or unexpected"},
		{"filter without string", `{__bucket__="default"} |= ip("1.2.3.4")`, "expected a quoted string"},
		{"empty selector", `{}`, "at least one matcher"},
		{"unterminated selector", `{__bucket__="default"`, "unterminated stream selector"},
		{"unterminated string", `{__bucket__="default}`, "unterminated string"},
		{"bad operator", `{__bucket__ ~ "x"}`, "expected one of"},
		{"bad regex", `{__bucket__=~"("}`, "invalid regular expression"},
		{"bad filter regex", `{__bucket__="x"} |~ "("`, "invalid regular expression"},
		{"empty compatible only", `{__bucket__=~".*"}`, "empty-compatible"},
		{"negative only", `{__bucket__!="x"}`, "empty-compatible"},
		{"missing comma", `{__bucket__="x" app="y"}`, "expected , or }"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseQuery(tc.query)
			e, ok := err.(*errs.Error) //nolint:errorlint // asserting the exact kind returned
			if !ok || e.Kind != errs.KindBadRequest {
				t.Fatalf("ParseQuery(%q) = %v, want a bad request", tc.query, err)
			}
			if got := e.Violations[0].Message; !strings.Contains(got, tc.want) || !strings.HasPrefix(got, "parse error at line 1, col ") {
				t.Fatalf("message %q does not contain %q", got, tc.want)
			}
		})
	}
}

func TestParseSelectorRejectsFilters(t *testing.T) {
	t.Parallel()
	if _, err := ParseSelector(`{__bucket__="x"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseSelector(`{__bucket__="x"} |= "y"`); err == nil {
		t.Fatal("a series match with a line filter was accepted")
	}
}

func TestMatching(t *testing.T) {
	t.Parallel()
	labels := map[string]string{"__bucket__": "sp_postgres", "container": "api", "level": "error"}
	get := func(n string) string { return labels[n] }
	tests := []struct {
		query string
		line  string
		want  bool
	}{
		{`{__bucket__="sp_postgres"}`, "x", true},
		{`{__bucket__="sp_postgres", container="api"}`, "x", true},
		{`{__bucket__="sp_postgres", container="web"}`, "x", false},
		{`{__bucket__="sp_postgres", container!="web"}`, "x", true},
		{`{__bucket__="sp_postgres", container=~"ap"}`, "x", false}, // anchored
		{`{__bucket__="sp_postgres", container=~"pi"}`, "x", false},
		{`{__bucket__="sp_postgres", container=~"a.i|web"}`, "x", true},
		{`{__bucket__="sp_postgres", container!~"a.*"}`, "x", false},
		{`{__bucket__="sp_postgres", missing=""}`, "x", true},
		{`{__bucket__="sp_postgres", missing!=""}`, "x", false},
		{`{__bucket__=~"sp_.*"}`, "x", true},
		{`{__bucket__="sp_postgres"} |= "ERR"`, "an ERROR here", true},
		{`{__bucket__="sp_postgres"} |= "err"`, "an ERROR here", false},
		{`{__bucket__="sp_postgres"} != "ERR"`, "an ERROR here", false},
		{`{__bucket__="sp_postgres"} |~ "E.R+"`, "an ERROR here", true}, // unanchored
		{`{__bucket__="sp_postgres"} |~ "(?i)error"`, "an ERROR here", true},
		{`{__bucket__="sp_postgres"} !~ "ERR"`, "an ERROR here", false},
		{`{__bucket__="sp_postgres"} |= "an" |= "here" != "warn"`, "an ERROR here", true},
		{`{__bucket__="sp_postgres"} |~ "a.*b"`, "a\nb", true},
	}
	for _, tc := range tests {
		q, err := ParseQuery(tc.query)
		if err != nil {
			t.Fatalf("ParseQuery(%q): %v", tc.query, err)
		}
		if got := q.MatchesLabels(get) && q.MatchesLine(tc.line); got != tc.want {
			t.Errorf("%s on %q = %v, want %v", tc.query, tc.line, got, tc.want)
		}
	}
}
