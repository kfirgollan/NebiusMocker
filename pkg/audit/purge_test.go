package audit

import (
	"slices"
	"testing"

	auditv2pb "github.com/nebius/gosdk/proto/nebius/audit/v2"
)

func TestLogPurgeTenant(t *testing.T) {
	t.Parallel()
	l, err := NewLog(4)
	if err != nil {
		t.Fatal(err)
	}
	other := testEvent("o")
	other.Resource.Hierarchy[0].Id = "tenant-other"
	// Wrap the ring: 6 appends into 4 slots, tenants a,o,a,o,a,o; seqs 3..6 remain.
	for i := range 6 {
		ev := testEvent("a")
		if i%2 == 1 {
			ev = other
		}
		if _, err := l.Append(ev, auditv2pb.EventType_CONTROL_PLANE); err != nil {
			t.Fatal(err)
		}
	}
	if n := l.PurgeTenant("tenant-a"); n != 2 {
		t.Fatalf("PurgeTenant removed %d, want 2", n)
	}
	if got, want := seqs(l, 0), []uint64{4, 6}; !slices.Equal(got, want) {
		t.Fatalf("after purge Since(0) = %v, want %v", got, want)
	}
	if _, err := l.Append(testEvent("a"), auditv2pb.EventType_CONTROL_PLANE); err != nil {
		t.Fatal(err)
	}
	if got, want := seqs(l, 0), []uint64{4, 6, 7}; !slices.Equal(got, want) {
		t.Fatalf("after append Since(0) = %v, want %v", got, want)
	}
	if n := l.PurgeTenant("tenant-a"); n != 1 || l.Len() != 2 {
		t.Fatalf("second purge removed %d (len %d), want 1 (len 2)", n, l.Len())
	}
}
