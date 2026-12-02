package store_test

import (
	"testing"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
)

func TestDeleteChildren(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	recs := []store.Record{
		{Kind: "a", ID: "a1", ParentID: "p1"},
		{Kind: "a.child", ID: "c1", ParentID: "a1"},
		{Kind: "a.child", ID: "c2", ParentID: "c1"},
		{Kind: "b", ID: "b1", ParentID: "p1"},
		{Kind: "other", ID: "o1", ParentID: "p1"},
		{Kind: "a", ID: "a2", ParentID: "p2"},
	}
	err := st.Update(ctx, func(tx store.Tx) error {
		for _, r := range recs {
			if _, err := tx.Put(r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // idempotent
		if err := st.Update(ctx, func(tx store.Tx) error { return store.DeleteChildren(tx, []string{"p1", "p3"}, "a", "b") }); err != nil {
			t.Fatalf("DeleteChildren: %v", err)
		}
	}
	err = st.View(ctx, func(tx store.Tx) error {
		for _, gone := range [][2]string{{"a", "a1"}, {"a.child", "c1"}, {"a.child", "c2"}, {"b", "b1"}} {
			if _, err := tx.Get(gone[0], gone[1]); err == nil {
				t.Errorf("%s/%s still exists", gone[0], gone[1])
			}
		}
		for _, kept := range [][2]string{{"other", "o1"}, {"a", "a2"}} {
			if _, err := tx.Get(kept[0], kept[1]); err != nil {
				t.Errorf("%s/%s: %v", kept[0], kept[1], err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
