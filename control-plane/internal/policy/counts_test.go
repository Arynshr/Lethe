package policy

import (
	"errors"
	"testing"
)

func TestCheckCounts(t *testing.T) {
	n := func(v int) *int { return &v }
	cases := []struct {
		name                        string
		submitted                   *int
		unknown, already, forgotten int
		err                         error
	}{
		{"all classified", n(10), 3, 2, 5, nil},
		{"all forgotten", n(4), 0, 0, 4, nil},
		{"one forgotten for a large request", n(5000), 0, 0, 1, ErrCountMismatch},
		{"over-reported", n(3), 1, 1, 2, ErrCountMismatch},
		{"no submitted count (legacy row) fails closed", nil, 0, 0, 1, ErrIndeterminate},
		{"zero submitted fails closed", n(0), 0, 0, 0, ErrIndeterminate},
		{"negative count fails closed", n(3), -1, 2, 2, ErrIndeterminate},
	}
	for _, c := range cases {
		if err := CheckCounts(c.submitted, c.unknown, c.already, c.forgotten); !errors.Is(err, c.err) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.err)
		}
	}
}
