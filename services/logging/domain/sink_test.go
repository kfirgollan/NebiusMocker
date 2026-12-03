package domain

import (
	"context"
	"testing"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

type recordingStore struct{ got []peer.LogEntry }

func (s *recordingStore) Append(_ context.Context, e []peer.LogEntry) error {
	s.got = append(s.got, e...)
	return nil
}

func (*recordingStore) Select(context.Context, string, time.Time, time.Time, func(peer.LogEntry) bool) ([]peer.LogEntry, error) {
	return nil, nil
}

func (*recordingStore) DeleteProjects(context.Context, []string) error { return nil }

func TestSinkAppend(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	st := &recordingStore{}
	sink := NewSink(st, clock.NewManual(now))
	ok := peer.LogEntry{ProjectID: "project-a", Bucket: "sp_mk8s_audit_logs", Labels: map[string]string{"cluster": "x"}, Line: "l"}
	if err := sink.Append(t.Context(), []peer.LogEntry{ok}); err != nil {
		t.Fatal(err)
	}
	if len(st.got) != 1 || !st.got[0].Time.Equal(now) {
		t.Fatalf("stored %+v, want the clock's now filled in", st.got)
	}
	for name, bad := range map[string]peer.LogEntry{
		"no project":      {Bucket: "default"},
		"no bucket":       {ProjectID: "project-a"},
		"bad bucket":      {ProjectID: "project-a", Bucket: "Bad Bucket"},
		"bucket as label": {ProjectID: "project-a", Bucket: "default", Labels: map[string]string{BucketLabel: "x"}},
		"bad label":       {ProjectID: "project-a", Bucket: "default", Labels: map[string]string{"a-b": "x"}},
	} {
		before := len(st.got)
		err := sink.Append(t.Context(), []peer.LogEntry{ok, bad})
		if e, isErr := err.(*errs.Error); !isErr || e.Kind != errs.KindBadRequest { //nolint:errorlint // asserting the exact kind returned
			t.Errorf("%s: err = %v, want a bad request", name, err)
		}
		if len(st.got) != before {
			t.Errorf("%s: a partial batch was stored", name)
		}
	}
}
