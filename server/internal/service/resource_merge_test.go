package service

import (
	"encoding/json"
	"testing"
)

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

func TestResourceLimitMerge(t *testing.T) {
	for _, c := range []struct {
		base, local, next, live, baseline int32
		conflict                          bool
	}{
		{0, 1, 5, 5, 5, false}, {5, 5, 0, 5, 5, false}, {5, 4, 0, 4, 5, false}, {5, 4, 5, 4, 5, false},
		{5, 4, 3, 4, 5, true}, {5, 3, 3, 3, 3, false}, {5, 5, 3, 3, 3, false}, {3, 3, 5, 5, 5, false},
	} {
		got, conflict := mergeResourceLimit(c.base, c.local, c.next, false)
		if got != c.live || conflict != c.conflict {
			t.Fatalf("%+v got %d %v", c, got, conflict)
		}
		if !conflict {
			old := ResourcePackage{Agents: []ResourceAgent{{Key: "a", MaxConcurrentTasks: c.base}}}
			candidate := ResourcePackage{Agents: []ResourceAgent{{Key: "a", MaxConcurrentTasks: c.next}}}
			objects, err := candidate.UpstreamObjects(LocalResourceState{Baseline: map[string]ResourceObject{"agent/a": old.Objects()[0]}})
			var baseline ResourceAgent
			if err != nil || json.Unmarshal(objects[0].Value, &baseline) != nil || baseline.MaxConcurrentTasks != c.baseline || candidate.Agents[0].MaxConcurrentTasks != c.next {
				t.Fatalf("baseline %+v: %+v %v", c, baseline, err)
			}
		} else {
			got, conflict = mergeResourceLimit(c.base, c.local, c.next, true)
			if got != c.next || conflict {
				t.Fatal("accept", c)
			}
		}
	}
}
