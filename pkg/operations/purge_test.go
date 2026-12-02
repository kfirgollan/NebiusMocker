package operations_test

import (
	"context"
	"testing"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/operations"
)

func TestRunningAndPurge(t *testing.T) {
	t.Parallel()
	clk := clock.NewManual(t0)
	e := newEngine(t, clk, time.Minute)
	e.Start(t.Context())
	t.Cleanup(e.Stop)
	for _, id := range []string{"disk-a", "disk-b"} {
		if _, err := e.Submit(t.Context(), operations.Spec{ResourceID: id, Work: func(context.Context) error { return nil }}); err != nil {
			t.Fatal(err)
		}
	}
	isA := func(op *operations.Operation) bool { return op.ResourceID == "disk-a" }

	running, err := e.Running(t.Context(), isA)
	if err != nil || len(running) != 1 || running[0].ResourceID != "disk-a" {
		t.Fatalf("Running = %v, %v; want the disk-a operation", running, err)
	}
	// A running operation is never purged.
	if n, err := e.Purge(t.Context(), isA); err != nil || n != 0 {
		t.Fatalf("Purge while running = %d, %v; want 0", n, err)
	}
}

func TestPurgeFinished(t *testing.T) {
	t.Parallel()
	e := newEngine(t, clock.NewManual(t0), 0)
	for _, id := range []string{"disk-a", "disk-a", "disk-b"} {
		if _, err := e.Submit(t.Context(), operations.Spec{ResourceID: id}); err != nil {
			t.Fatal(err)
		}
	}
	isA := func(op *operations.Operation) bool { return op.ResourceID == "disk-a" }
	if running, err := e.Running(t.Context(), isA); err != nil || len(running) != 0 {
		t.Fatalf("Running = %v, %v; want none (inline completion)", running, err)
	}
	if n, err := e.Purge(t.Context(), isA); err != nil || n != 2 {
		t.Fatalf("Purge = %d, %v; want 2", n, err)
	}
	if ops, _ := e.ListByResource(t.Context(), "disk-a"); len(ops) != 0 {
		t.Fatalf("disk-a operations survived the purge: %v", ops)
	}
	if ops, _ := e.ListByResource(t.Context(), "disk-b"); len(ops) != 1 {
		t.Fatalf("disk-b operations = %v, want 1", ops)
	}
}
