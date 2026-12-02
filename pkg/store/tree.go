package store

import (
	"errors"
	"fmt"
)

// Subtree returns every record below parentID (its children, their children,
// …), of any kind, depth-first in creation order. parentID itself is not
// included. A record's ID is the ParentID of its children whatever their
// kind. Side records may share their owner's ID and name it as their parent
// (ID == ParentID, e.g. a KMS key's material): each ID is walked once, so
// such records, and any other cycle, are listed once and never loop.
func Subtree(tx Tx, parentID string) ([]Record, error) {
	var out []Record
	walked := map[string]bool{}
	var walk func(id string) error
	walk = func(id string) error {
		if walked[id] {
			return nil
		}
		walked[id] = true
		children, err := tx.List(ListQuery{ParentID: id, AnyKind: true})
		if err != nil {
			return fmt.Errorf("store: children of %s: %w", id, err)
		}
		for _, c := range children {
			out = append(out, c)
			if err := walk(c.ID); err != nil {
				return err
			}
		}
		return nil
	}
	if parentID == "" {
		return nil, errors.New("store: Subtree needs a parent ID (\"\" would select every root)")
	}
	if err := walk(parentID); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteTree deletes the record kind/id and every record below it. A missing
// root is not an error, so DeleteTree is idempotent; descendants are deleted
// even when the root is already gone.
func DeleteTree(tx Tx, kind, id string) error {
	if id == "" {
		return errors.New("store: DeleteTree needs an ID")
	}
	below, err := Subtree(tx, id)
	if err != nil {
		return err
	}
	for _, r := range below {
		if err := tx.Delete(r.Kind, r.ID); err != nil && !errors.Is(err, ErrNotFound) {
			return fmt.Errorf("store: delete %s %s: %w", r.Kind, r.ID, err)
		}
	}
	if err := tx.Delete(kind, id); err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: delete %s %s: %w", kind, id, err)
	}
	return nil
}
