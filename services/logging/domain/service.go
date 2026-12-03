package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// Limits and defaults of the read API (Loki's).
const (
	DefaultLimit = 100
	MaxLimit     = 5000
	// DefaultLookback is how far back a query without start reaches.
	DefaultLookback = time.Hour

	// ProjectKind is the NID type prefix of projects.
	ProjectKind   = "project"
	projectPrefix = ProjectKind + "-"
)

// ReadPermission is what a principal needs on the project to read its logs.
// The seeded viewer role grants it through *.*.list.
var ReadPermission = authz.Perm("logging", "logs", authz.VerbList)

// Direction orders the entries of a query result.
type Direction int

// Query directions.
const (
	DirectionUnspecified Direction = iota
	// DirectionBackward returns the newest entries first (the default).
	DirectionBackward
	DirectionForward
)

// Entry is one returned log line.
type Entry struct {
	Time time.Time
	Line string
}

// Stream is the entries sharing one label set (__bucket__ included).
type Stream struct {
	Labels  map[string]string
	Entries []Entry
}

// RangeRequest is a log query over a time range [Start, End).
type RangeRequest struct {
	Query     string
	Start     time.Time // zero: End - 1h
	End       time.Time // zero: now
	Limit     int       // zero: 100
	Direction Direction // unspecified: backward
}

// Deps are the service's dependencies; all are required.
type Deps struct {
	Store      LogStore
	Tokens     TokenVerifier
	Hierarchy  Hierarchy
	Authorizer Authorizer
	Mode       authz.Mode
	Clock      clock.Clock
	Log        *slog.Logger
}

// Service is the Loki-compatible read side of Observability Logs.
type Service struct {
	Deps
}

// NewService validates deps.
func NewService(d Deps) (*Service, error) {
	if d.Store == nil || d.Tokens == nil || d.Hierarchy == nil || d.Authorizer == nil || d.Clock == nil || d.Log == nil {
		return nil, errors.New("logging: service dependencies must not be nil")
	}
	return &Service{Deps: d}, nil
}

// Authorize authenticates the bearer token and checks that the project exists
// and, under authz enforce, that the principal holds ReadPermission on it.
// It returns errs.Unauthenticated, errs.NotFound or errs.PermissionDenied.
func (s *Service) Authorize(ctx context.Context, token, projectID string) error {
	if token == "" {
		return errs.Unauthenticated("a bearer token is required: Authorization: Bearer <IAM access token>")
	}
	principal, ok := s.Tokens.Principal(token)
	if !ok {
		return errs.Unauthenticated("invalid IAM token")
	}
	if !strings.HasPrefix(projectID, projectPrefix) {
		return errs.NotFound(projectID)
	}
	if _, err := s.Hierarchy.Parent(ctx, projectID); err != nil {
		return err //nolint:wrapcheck // the hierarchy returns errs kinds the api maps to a status
	}
	if s.Mode == authz.ModeOff {
		return nil
	}
	d, err := s.Authorizer.Check(ctx, principal, ReadPermission, projectID)
	if err != nil {
		return fmt.Errorf("authorize %s on %s: %w", ReadPermission, projectID, err)
	}
	if d.Allowed {
		return nil
	}
	s.Log.WarnContext(ctx, "logs read denied", "principal", principal, "project", projectID,
		"enforced", s.Mode == authz.ModeEnforce, "reason", d.Reason)
	if s.Mode != authz.ModeEnforce {
		return nil
	}
	return &errs.Error{Kind: errs.KindPermissionDenied, ResourceID: projectID, Message: "permission " + string(ReadPermission) + " denied"}
}

// QueryRange runs a log query. A query without a __bucket__ matcher selects
// nothing.
func (s *Service) QueryRange(ctx context.Context, projectID string, req RangeRequest) ([]Stream, error) {
	q, err := ParseQuery(req.Query)
	if err != nil {
		return nil, err
	}
	start, end, err := s.window(req.Start, req.End)
	if err != nil {
		return nil, err
	}
	limit := req.Limit
	switch {
	case limit == 0:
		limit = DefaultLimit
	case limit < 0 || limit > MaxLimit:
		return nil, errs.BadRequest(errs.Violation{Field: "limit", Message: fmt.Sprintf("max entries limit per query exceeded, limit > max_entries_limit (%d > %d)", limit, MaxLimit)})
	}
	if !q.HasBucket() {
		return []Stream{}, nil
	}
	matched, err := s.matching(ctx, projectID, q, start, end)
	if err != nil {
		return nil, err
	}
	forward := req.Direction == DirectionForward
	slices.SortStableFunc(matched, func(a, b peer.LogEntry) int {
		if forward {
			return a.Time.Compare(b.Time)
		}
		return b.Time.Compare(a.Time)
	})
	if len(matched) > limit {
		matched = matched[:limit]
	}
	return group(matched), nil
}

// QueryAt runs a log query for the entries at exactly one instant (Loki's
// instant query).
func (s *Service) QueryAt(ctx context.Context, projectID, query string, at time.Time, limit int, dir Direction) ([]Stream, error) {
	if at.IsZero() {
		at = s.Clock.Now()
	}
	return s.QueryRange(ctx, projectID, RangeRequest{Query: query, Start: at, End: at.Add(time.Nanosecond), Limit: limit, Direction: dir})
}

// Window is a time range plus an optional query narrowing it (label and
// series listings).
type Window struct {
	Start, End time.Time
	Query      string // optional, a log query
}

// Labels lists the label names of the project's streams in the window.
func (s *Service) Labels(ctx context.Context, projectID string, w Window) ([]string, error) {
	entries, err := s.windowEntries(ctx, projectID, w)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[BucketLabel] = true
		for k := range e.Labels {
			names[k] = true
		}
	}
	return slices.Sorted(maps.Keys(names)), nil
}

// LabelValues lists the values of one label in the window.
func (s *Service) LabelValues(ctx context.Context, projectID, name string, w Window) ([]string, error) {
	entries, err := s.windowEntries(ctx, projectID, w)
	if err != nil {
		return nil, err
	}
	values := map[string]bool{}
	for _, e := range entries {
		if v := labelOf(e, name); v != "" {
			values[v] = true
		}
	}
	return slices.Sorted(maps.Keys(values)), nil
}

// Series lists the distinct label sets of the streams selected by any of the
// selectors (each a bare stream selector).
func (s *Service) Series(ctx context.Context, projectID string, selectors []string, w Window) ([]map[string]string, error) {
	start, end, err := s.window(w.Start, w.End)
	if err != nil {
		return nil, err
	}
	seen := map[string]map[string]string{}
	for _, sel := range selectors {
		q, err := ParseSelector(sel)
		if err != nil {
			return nil, err
		}
		if !q.HasBucket() {
			continue
		}
		matched, err := s.matching(ctx, projectID, q, start, end)
		if err != nil {
			return nil, err
		}
		for _, e := range matched {
			seen[streamKey(e)] = streamLabels(e)
		}
	}
	keys := slices.Sorted(maps.Keys(seen))
	out := make([]map[string]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, seen[k])
	}
	return out, nil
}

// windowEntries returns the entries of the window, narrowed by its query.
func (s *Service) windowEntries(ctx context.Context, projectID string, w Window) ([]peer.LogEntry, error) {
	start, end, err := s.window(w.Start, w.End)
	if err != nil {
		return nil, err
	}
	if w.Query == "" {
		return s.Store.Select(ctx, projectID, start, end, func(peer.LogEntry) bool { return true })
	}
	q, err := ParseQuery(w.Query)
	if err != nil {
		return nil, err
	}
	if !q.HasBucket() {
		return nil, nil
	}
	return s.matching(ctx, projectID, q, start, end)
}

func (s *Service) matching(ctx context.Context, projectID string, q Query, start, end time.Time) ([]peer.LogEntry, error) {
	out, err := s.Store.Select(ctx, projectID, start, end, func(e peer.LogEntry) bool {
		return q.MatchesLabels(func(name string) string { return labelOf(e, name) }) && q.MatchesLine(e.Line)
	})
	if err != nil {
		return nil, fmt.Errorf("select log entries: %w", err)
	}
	return out, nil
}

// window fills the defaults and validates the range.
func (s *Service) window(from, to time.Time) (start, end time.Time, err error) {
	start, end = from, to
	if end.IsZero() {
		end = s.Clock.Now()
	}
	if start.IsZero() {
		start = end.Add(-DefaultLookback)
	}
	if !end.After(start) {
		return start, end, errs.BadRequest(errs.Violation{Field: "end", Message: "end timestamp must not be before or equal to start time"})
	}
	return start, end, nil
}

func labelOf(e peer.LogEntry, name string) string {
	if name == BucketLabel {
		return e.Bucket
	}
	return e.Labels[name]
}

func streamLabels(e peer.LogEntry) map[string]string {
	l := maps.Clone(e.Labels)
	if l == nil {
		l = map[string]string{}
	}
	l[BucketLabel] = e.Bucket
	return l
}

func streamKey(e peer.LogEntry) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(streamLabels(e))) {
		fmt.Fprintf(&b, "%s=%q,", k, labelOf(e, k))
	}
	return b.String()
}

// group splits ordered entries into streams, in order of first appearance.
func group(entries []peer.LogEntry) []Stream {
	idx := map[string]int{}
	out := []Stream{}
	for _, e := range entries {
		k := streamKey(e)
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, Stream{Labels: streamLabels(e)})
		}
		out[i].Entries = append(out[i].Entries, Entry{Time: e.Time, Line: e.Line})
	}
	return out
}
