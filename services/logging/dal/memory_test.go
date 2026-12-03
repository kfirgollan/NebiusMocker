package dal

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

func entry(project string, i int) peer.LogEntry {
	return peer.LogEntry{
		ProjectID: project, Bucket: "default", Labels: map[string]string{"n": strconv.Itoa(i)},
		Time: time.Unix(0, int64(i)), Line: fmt.Sprintf("line %d", i),
	}
}

func all(t *testing.T, m *Memory, project string) []peer.LogEntry {
	t.Helper()
	got, err := m.Select(t.Context(), project, time.Unix(0, 0), time.Unix(0, 1<<40), func(peer.LogEntry) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestMemoryDropsOldestPastBound(t *testing.T) {
	t.Parallel()
	m, err := NewMemory(3)
	if err != nil {
		t.Fatal(err)
	}
	var batch []peer.LogEntry
	for i := 1; i <= 5; i++ {
		batch = append(batch, entry("project-a", i))
	}
	if err := m.Append(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	got := all(t, m, "project-a")
	if len(got) != 3 || got[0].Line != "line 3" || got[2].Line != "line 5" {
		t.Fatalf("got %+v, want lines 3..5 in arrival order", got)
	}
}

func TestMemorySelectScopesAndCopies(t *testing.T) {
	t.Parallel()
	m, err := NewMemory(10)
	if err != nil {
		t.Fatal(err)
	}
	e := entry("project-a", 1)
	if err := m.Append(t.Context(), []peer.LogEntry{e, entry("project-b", 2), entry("project-a", 3)}); err != nil {
		t.Fatal(err)
	}
	e.Labels["n"] = "mutated" // the store keeps its own copy
	got := all(t, m, "project-a")
	if len(got) != 2 || got[0].Labels["n"] != "1" {
		t.Fatalf("got %+v", got)
	}
	// from is inclusive, to exclusive.
	ranged, _ := m.Select(t.Context(), "project-a", time.Unix(0, 1), time.Unix(0, 3), func(peer.LogEntry) bool { return true })
	if len(ranged) != 1 || ranged[0].Line != "line 1" {
		t.Fatalf("range = %+v", ranged)
	}
}

func TestMemoryDeleteProjects(t *testing.T) {
	t.Parallel()
	m, err := NewMemory(4)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 6; i++ { // wraps the ring
		project := "project-a"
		if i%2 == 0 {
			project = "project-b"
		}
		if err := m.Append(t.Context(), []peer.LogEntry{entry(project, i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.DeleteProjects(t.Context(), []string{"project-a"}); err != nil {
		t.Fatal(err)
	}
	if got := all(t, m, "project-a"); len(got) != 0 {
		t.Fatalf("project-a kept %+v", got)
	}
	if got := all(t, m, "project-b"); len(got) != 2 {
		t.Fatalf("project-b = %+v", got)
	}
	if err := m.Append(t.Context(), []peer.LogEntry{entry("project-a", 7)}); err != nil {
		t.Fatal(err)
	}
	if got := all(t, m, "project-a"); len(got) != 1 {
		t.Fatalf("append after delete = %+v", got)
	}
}

func TestNewMemoryRejectsZero(t *testing.T) {
	t.Parallel()
	if _, err := NewMemory(0); err == nil {
		t.Fatal("zero bound accepted")
	}
}
