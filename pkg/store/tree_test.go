package store

import (
	"slices"
	"testing"
)

func ids(rs []Record) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

func treeFixture(t *testing.T) *Memory {
	t.Helper()
	m := NewMemory()
	put(t, m, Record{Kind: "tenant", ID: "t1"})
	put(t, m, Record{Kind: "project", ID: "p1", ParentID: "t1"})
	put(t, m, Record{Kind: "network", ID: "n1", ParentID: "p1"})
	put(t, m, Record{Kind: "subnet", ID: "s1", ParentID: "n1"})
	put(t, m, Record{Kind: "subnet.material", ID: "s1", ParentID: "s1"}) // side record: ID == ParentID
	put(t, m, Record{Kind: "group", ID: "g1", ParentID: "t1"})
	put(t, m, Record{Kind: "tenant", ID: "t2"})
	put(t, m, Record{Kind: "project", ID: "p2", ParentID: "t2"})
	return m
}

func TestSubtree(t *testing.T) {
	t.Parallel()
	m := treeFixture(t)
	err := m.View(t.Context(), func(tx Tx) error {
		got, err := Subtree(tx, "t1")
		if err != nil {
			return err
		}
		if want := []string{"p1", "n1", "s1", "s1", "g1"}; !slices.Equal(ids(got), want) {
			t.Errorf("Subtree(t1) = %v, want %v", ids(got), want)
		}
		if _, err := Subtree(tx, ""); err == nil {
			t.Error("Subtree(\"\") succeeded, want an error")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDeleteTreeIsIdempotentAndScoped(t *testing.T) {
	t.Parallel()
	m := treeFixture(t)
	for range 2 {
		if err := m.Update(t.Context(), func(tx Tx) error { return DeleteTree(tx, "tenant", "t1") }); err != nil {
			t.Fatalf("DeleteTree: %v", err)
		}
	}
	err := m.View(t.Context(), func(tx Tx) error {
		left, err := Subtree(tx, "t1")
		if err != nil {
			return err
		}
		if len(left) != 0 {
			t.Errorf("leftovers under t1: %v", ids(left))
		}
		if _, err := tx.Get("tenant", "t1"); err == nil {
			t.Error("t1 still exists")
		}
		other, err := Subtree(tx, "t2")
		if err != nil {
			return err
		}
		if !slices.Equal(ids(other), []string{"p2"}) {
			t.Errorf("t2 subtree = %v, want [p2]", ids(other))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
