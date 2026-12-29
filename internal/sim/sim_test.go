package sim

import (
	"strings"
	"testing"
)

func steps(names ...string) Actor {
	return func(yield func(string) bool) {
		for _, name := range names {
			if !yield(name) {
				return
			}
		}
	}
}

func TestRunsEveryActorToItsEnd(t *testing.T) {
	s := New(1)
	s.Spawn("a", steps("one", "two"))
	s.Spawn("b", steps("three"))
	taken, err := s.Run(100)
	if err != nil || taken != 5 { // three steps, and two that find an actor done
		t.Errorf("%d steps, %v", taken, err)
	}
	for _, want := range []string{"a one", "a two", "b three", "a done", "b done"} {
		if !strings.Contains(strings.Join(s.trace, "\n"), want) {
			t.Errorf("%q is not in the trace %q", want, s.trace)
		}
	}
}

func TestStopsAtABrokenInvariantAndNamesTheSeed(t *testing.T) {
	s, count := New(9), 0
	s.Spawn("a", steps("one", "two", "three"))
	s.Invariants = append(s.Invariants, func() string {
		if count++; count == 2 {
			return "two is too many"
		}
		return ""
	})
	if taken, err := s.Run(100); taken != 2 || err == nil || err.Error() != "seed 9, step 2: two is too many" {
		t.Errorf("%d steps, %v", taken, err)
	}
}

func TestGivesUpOnARunThatNeverEnds(t *testing.T) {
	_, err := Explore(1, func(seed uint64) *Sim {
		s := New(seed)
		s.Spawn("a", func(yield func(string) bool) {
			for yield("again") {
			}
		})
		return s
	})
	if err == nil {
		t.Error("no complaint")
	}
}

func TestSeedsDecideTheOrder(t *testing.T) {
	digests := map[string]bool{}
	for seed := range uint64(20) {
		var twice [2]string
		for i := range twice {
			s := New(seed)
			s.Spawn("a", steps("1", "2", "3"))
			s.Spawn("b", steps("1", "2", "3"))
			s.Run(100)
			twice[i] = s.Digest()
		}
		if twice[0] != twice[1] {
			t.Errorf("seed %d did not replay", seed)
		}
		digests[twice[0]] = true
	}
	if len(digests) < 15 {
		t.Errorf("20 seeds gave only %d runs", len(digests))
	}
}
