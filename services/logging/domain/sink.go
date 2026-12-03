package domain

import (
	"context"
	"fmt"
	"regexp"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

var (
	bucketRE    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	labelNameRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

// Sink is the peer.Logs capability: other areas append entries to a
// project's buckets through it.
type Sink struct {
	store LogStore
	clk   clock.Clock
}

var _ peer.Logs = (*Sink)(nil)

// NewSink returns the sink over store. Entries without a time get the
// clock's now.
func NewSink(store LogStore, clk clock.Clock) *Sink { return &Sink{store: store, clk: clk} }

// Append validates and stores entries. Nothing is stored if any entry is
// invalid (errs.KindBadRequest).
func (s *Sink) Append(ctx context.Context, entries []peer.LogEntry) error {
	out := make([]peer.LogEntry, len(entries))
	for i, e := range entries {
		if e.ProjectID == "" {
			return errs.BadRequest(errs.Violation{Field: "project_id", Message: "must not be empty"})
		}
		if !bucketRE.MatchString(e.Bucket) {
			return errs.BadRequest(errs.Violation{Field: "bucket", Message: fmt.Sprintf("%q is not a valid bucket name", e.Bucket)})
		}
		for k := range e.Labels {
			if !labelNameRE.MatchString(k) || k == BucketLabel {
				return errs.BadRequest(errs.Violation{Field: "labels", Message: fmt.Sprintf("%q is not a valid stream label", k)})
			}
		}
		if e.Time.IsZero() {
			e.Time = s.clk.Now()
		}
		out[i] = e
	}
	return s.store.Append(ctx, out)
}

// PurgeProjects drops every entry of the projects.
func (s *Sink) PurgeProjects(ctx context.Context, projectIDs []string) error {
	return s.store.DeleteProjects(ctx, projectIDs)
}
