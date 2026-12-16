package service

import "testing"

func TestResourceMerge(t *testing.T) {
	for _, c := range []struct {
		base, local, next, want string
		conflict                bool
	}{
		{"A", "A", "B", "B", false}, {"A", "B", "B", "B", false}, {"A", "B", "A", "B", false}, {"A", "X", "B", "X", true}, {"A", "A", "", "A", true}, {"", "B", "B", "B", false}, {"A", "", "A", "", false},
	} {
		got, conflict := MergeResourceValue(c.base, c.local, c.next, false)
		if got != c.want || conflict != c.conflict {
			t.Fatalf("%+v => %q, %t", c, got, conflict)
		}
	}
}
