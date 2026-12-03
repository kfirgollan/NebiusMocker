// Package domain holds the logic of Observability Logs: the LogQL subset, the
// log store port, the append sink and the Loki-compatible read service.
package domain

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// BucketLabel is the stream label naming a log bucket. Every query must
// select it.
const BucketLabel = "__bucket__"

// MatchOp is a stream selector operator.
type MatchOp int

// Stream selector operators.
const (
	MatchUnspecified MatchOp = iota
	MatchEqual
	MatchNotEqual
	MatchRegexp
	MatchNotRegexp
)

// Matcher is one `label op "value"` pair of a stream selector.
type Matcher struct {
	Name  string
	Op    MatchOp
	Value string
	re    *regexp.Regexp // fully anchored, for the regexp operators
}

// Matches reports whether a label value (empty for an absent label) satisfies
// the matcher.
func (m Matcher) Matches(v string) bool {
	switch m.Op {
	case MatchEqual:
		return v == m.Value
	case MatchNotEqual:
		return v != m.Value
	case MatchRegexp:
		return m.re.MatchString(v)
	case MatchNotRegexp:
		return !m.re.MatchString(v)
	case MatchUnspecified:
	}
	return false
}

// emptyCompatible reports whether the matcher also matches an absent label.
func (m Matcher) emptyCompatible() bool { return m.Matches("") }

// FilterOp is a line filter operator.
type FilterOp int

// Line filter operators.
const (
	FilterUnspecified FilterOp = iota
	FilterContains
	FilterNotContains
	FilterRegexp
	FilterNotRegexp
)

// LineFilter is one `|= "x"`, `!= "x"`, `|~ "re"` or `!~ "re"` stage.
type LineFilter struct {
	Op    FilterOp
	Value string
	re    *regexp.Regexp // unanchored
}

// Matches reports whether the line passes the filter.
func (f LineFilter) Matches(line string) bool {
	switch f.Op {
	case FilterContains:
		return strings.Contains(line, f.Value)
	case FilterNotContains:
		return !strings.Contains(line, f.Value)
	case FilterRegexp:
		return f.re.MatchString(line)
	case FilterNotRegexp:
		return !f.re.MatchString(line)
	case FilterUnspecified:
	}
	return false
}

// Query is a parsed LogQL log query: a stream selector and line filters.
type Query struct {
	Matchers []Matcher
	Filters  []LineFilter
}

// HasBucket reports whether the selector names the __bucket__ label.
func (q Query) HasBucket() bool {
	for _, m := range q.Matchers {
		if m.Name == BucketLabel {
			return true
		}
	}
	return false
}

// MatchesLabels reports whether the stream selector accepts the labels
// (the __bucket__ label included).
func (q Query) MatchesLabels(labels func(name string) string) bool {
	for _, m := range q.Matchers {
		if !m.Matches(labels(m.Name)) {
			return false
		}
	}
	return true
}

// MatchesLine reports whether line passes every line filter.
func (q Query) MatchesLine(line string) bool {
	for _, f := range q.Filters {
		if !f.Matches(line) {
			return false
		}
	}
	return true
}

// ParseQuery parses a LogQL log query: a stream selector followed by line
// filters. Everything else (parsers, formatters, metric queries) is rejected
// with errs.KindBadRequest naming the unsupported part.
func ParseQuery(s string) (Query, error) {
	p := parser{s: s}
	q, err := p.query()
	if err != nil {
		return Query{}, errs.BadRequest(errs.Violation{Field: "query", Message: err.Error()})
	}
	return q, nil
}

// ParseSelector parses a bare stream selector (a series match).
func ParseSelector(s string) (Query, error) {
	p := parser{s: s, selectorOnly: true}
	q, err := p.query()
	if err != nil {
		return Query{}, errs.BadRequest(errs.Violation{Field: "match", Message: err.Error()})
	}
	return q, nil
}

type parser struct {
	s   string
	pos int
	// selectorOnly rejects anything after the stream selector.
	selectorOnly bool
}

func (p *parser) errf(format string, args ...any) error {
	return fmt.Errorf("parse error at line 1, col %d: %s", p.pos+1, fmt.Sprintf(format, args...))
}

func (p *parser) skipSpace() {
	for p.pos < len(p.s) && strings.ContainsRune(" \t\r\n", rune(p.s[p.pos])) {
		p.pos++
	}
}

func (p *parser) eof() bool { return p.pos >= len(p.s) }

func (p *parser) hasPrefix(prefix string) bool { return strings.HasPrefix(p.s[p.pos:], prefix) }

func (p *parser) query() (Query, error) {
	var q Query
	p.skipSpace()
	if p.eof() {
		return q, p.errf("empty query: a stream selector such as {__bucket__=\"default\"} is required")
	}
	if p.s[p.pos] != '{' {
		return q, p.errf("unsupported expression %q: only log queries that start with a stream selector are supported (no metric queries, aggregations or functions)", p.rest())
	}
	var err error
	if q.Matchers, err = p.selector(); err != nil {
		return q, err
	}
	if err := checkSelector(q.Matchers); err != nil {
		return q, p.errf("%s", err)
	}
	for {
		p.skipSpace()
		if p.eof() {
			return q, nil
		}
		if p.selectorOnly {
			return q, p.errf("unexpected %q after the stream selector: a series match is a bare selector", p.rest())
		}
		f, err := p.lineFilter()
		if err != nil {
			return q, err
		}
		q.Filters = append(q.Filters, f)
	}
}

// rest returns a short excerpt of the unparsed input for messages.
func (p *parser) rest() string {
	r := p.s[p.pos:]
	if len(r) > 24 {
		r = r[:24] + "..."
	}
	return r
}

func checkSelector(ms []Matcher) error {
	for _, m := range ms {
		if !m.emptyCompatible() {
			return nil
		}
	}
	return errors.New("queries require at least one regexp or equality matcher that does not have an empty-compatible value. For instance, app=~\".*\" does not meet this requirement, but app=~\".+\" will")
}

func (p *parser) selector() ([]Matcher, error) {
	p.pos++ // {
	var ms []Matcher
	for {
		p.skipSpace()
		if p.eof() {
			return nil, p.errf("unterminated stream selector, expected }")
		}
		if p.s[p.pos] == '}' {
			p.pos++
			if len(ms) == 0 {
				return nil, p.errf("queries require at least one matcher")
			}
			return ms, nil
		}
		if len(ms) > 0 {
			if p.s[p.pos] != ',' {
				return nil, p.errf("unexpected %q in stream selector, expected , or }", p.rest())
			}
			p.pos++
			p.skipSpace()
			if !p.eof() && p.s[p.pos] == '}' { // trailing comma
				continue
			}
		}
		m, err := p.matcher()
		if err != nil {
			return nil, err
		}
		ms = append(ms, m)
	}
}

func (p *parser) matcher() (Matcher, error) {
	start := p.pos
	for p.pos < len(p.s) && isIdentChar(p.s[p.pos], p.pos > start) {
		p.pos++
	}
	if p.pos == start {
		return Matcher{}, p.errf("expected a label name, got %q", p.rest())
	}
	m := Matcher{Name: p.s[start:p.pos]}
	p.skipSpace()
	switch {
	case p.hasPrefix("=~"):
		m.Op, p.pos = MatchRegexp, p.pos+2
	case p.hasPrefix("!~"):
		m.Op, p.pos = MatchNotRegexp, p.pos+2
	case p.hasPrefix("!="):
		m.Op, p.pos = MatchNotEqual, p.pos+2
	case p.hasPrefix("="):
		m.Op, p.pos = MatchEqual, p.pos+1
	default:
		return Matcher{}, p.errf("expected one of = != =~ !~ after label %q, got %q", m.Name, p.rest())
	}
	p.skipSpace()
	v, err := p.str()
	if err != nil {
		return Matcher{}, err
	}
	m.Value = v
	if m.Op == MatchRegexp || m.Op == MatchNotRegexp {
		if m.re, err = regexp.Compile("^(?:" + v + ")$"); err != nil {
			return Matcher{}, p.errf("invalid regular expression %q: %s", v, err)
		}
	}
	return m, nil
}

func isIdentChar(c byte, notFirst bool) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (notFirst && c >= '0' && c <= '9')
}

// str reads a double-quoted (with escapes) or backtick-quoted string.
func (p *parser) str() (string, error) {
	if p.eof() || (p.s[p.pos] != '"' && p.s[p.pos] != '`') {
		return "", p.errf("expected a quoted string, got %q (only string arguments are supported)", p.rest())
	}
	quote := p.s[p.pos]
	i := p.pos + 1
	for i < len(p.s) {
		switch {
		case quote == '"' && p.s[i] == '\\':
			i += 2
			continue
		case p.s[i] == quote:
			v, err := strconv.Unquote(p.s[p.pos : i+1])
			if err != nil {
				return "", p.errf("invalid string literal %s: %s", p.s[p.pos:i+1], err)
			}
			p.pos = i + 1
			return v, nil
		}
		i++
	}
	return "", p.errf("unterminated string literal")
}

func (p *parser) lineFilter() (LineFilter, error) {
	var f LineFilter
	switch {
	case p.hasPrefix("|="):
		f.Op = FilterContains
	case p.hasPrefix("!="):
		f.Op = FilterNotContains
	case p.hasPrefix("|~"):
		f.Op = FilterRegexp
	case p.hasPrefix("!~"):
		f.Op = FilterNotRegexp
	case p.hasPrefix("|"):
		return f, p.errf("unsupported pipeline stage %q: only the line filters |= != |~ !~ are supported (no parsers such as | json, | logfmt, | pattern, label filters, line_format or label_format)", p.rest())
	default:
		return f, p.errf("unsupported or unexpected %q after the stream selector: only the line filters |= != |~ !~ are supported", p.rest())
	}
	p.pos += 2
	p.skipSpace()
	v, err := p.str()
	if err != nil {
		return f, err
	}
	f.Value = v
	if f.Op == FilterRegexp || f.Op == FilterNotRegexp {
		if f.re, err = regexp.Compile("(?s)" + v); err != nil {
			return f, p.errf("invalid regular expression %q: %s", v, err)
		}
	}
	return f, nil
}
