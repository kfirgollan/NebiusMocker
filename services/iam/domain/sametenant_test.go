package domain

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

type rootsHierarchy map[string]string

func (h rootsHierarchy) Root(_ context.Context, id string) (string, error) {
	r, ok := h[id]
	if !ok {
		return "", errs.NotFound(id)
	}
	if r == "boom" {
		return "", errors.New("store down")
	}
	return r, nil
}

func TestRequireSameTenant(t *testing.T) {
	t.Parallel()
	h := rootsHierarchy{"a": "t1", "b": "t1", "c": "t2", "p": "t1", "bad": "boom"}
	tests := []struct {
		name, ref, parent string
		want              errs.Kind
		wantErr           bool
	}{
		{"same tenant", "a", "p", errs.KindUnknown, false},
		{"foreign tenant", "c", "p", errs.KindNotFound, true},
		{"missing ref", "zzz", "p", errs.KindNotFound, true},
		{"lookup failure", "bad", "p", errs.KindUnknown, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := requireSameTenant(t.Context(), h, tt.ref, tt.parent)
			if (err != nil) != tt.wantErr || errs.KindOf(err) != tt.want {
				t.Fatalf("err = %v (kind %v), want kind %v", err, errs.KindOf(err), tt.want)
			}
			if err != nil && (strings.Contains(err.Error(), "t2") || strings.Contains(err.Error(), "t1")) {
				t.Fatalf("error leaks tenant: %v", err)
			}
		})
	}
}
