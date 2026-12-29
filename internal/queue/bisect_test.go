package queue

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/jaykv/sluice/internal/testkit"
)

func verdict(red bool) Verdict {
	if red {
		return Red
	}
	return Green
}

func TestFindsEverySingleFaultInLogNRuns(t *testing.T) {
	for count := 1; count <= 64; count++ {
		for fault := 1; fault <= count; fault++ {
			var asked []int
			got, err := FirstRed(count, func(k int) Verdict {
				if asked = append(asked, k); len(asked) > 100 {
					panic("the search goes on forever")
				}
				return verdict(k >= fault)
			})
			testkit.Must(t, err)
			if got != fault || len(asked) > int(math.Ceil(math.Log2(float64(count)))) {
				t.Fatalf("fault %d of %d: found %d after asking %v", fault, count, got, asked)
			}
			if slices.ContainsFunc(asked, func(k int) bool { return k <= 0 || k >= count }) {
				t.Fatalf("fault %d of %d: asked %v, whose ends are known", fault, count, asked)
			}
		}
	}
}

func TestWithManyFaultsTheResultIsStillABoundary(t *testing.T) {
	for bits := range 1 << 7 {
		red := func(k int) bool { return k == 8 || k > 0 && bits>>(k-1)&1 == 1 }
		got, err := FirstRed(8, func(k int) Verdict { return verdict(red(k)) })
		testkit.Must(t, err)
		if !red(got) || red(got-1) {
			t.Fatalf("faults %07b: %d is no boundary", bits, got)
		}
	}
}

func TestNoAnswerStopsTheSearch(t *testing.T) {
	got, err := FirstRed(3, func(int) Verdict { return Unknown })
	testkit.Same(t, "boundary", got, 0)
	testkit.Same(t, "is ErrNoVerdict", errors.Is(err, ErrNoVerdict), true)
	testkit.Same(t, "text", err.Error(), "no verdict for prefix 1")
}

func TestOneChangeNeedsNoRun(t *testing.T) {
	got, err := FirstRed(1, func(int) Verdict { t.Error("ran the gate"); return Red })
	testkit.Must(t, err)
	testkit.Same(t, "boundary", got, 1)
	if got, err := FirstRed(0, nil); err == nil || got != 0 {
		t.Errorf("searched nothing, found %d", got)
	}
}

func TestProbe(t *testing.T) {
	testkit.Same(t, "probes", []int{Probe(0, 2), Probe(0, 3), Probe(4, 9)}, []int{1, 1, 6})
}

func TestSearchesAsRecorded(t *testing.T) {
	for i, row := range testkit.Recorded[struct {
		Count, Found int
		Red, Asked   []int
	}](t, "bisect") {
		asked := []int{}
		got, err := FirstRed(row.Count, func(k int) Verdict {
			if asked = append(asked, k); len(asked) > 100 {
				panic("the search goes on forever")
			}
			return verdict(slices.Contains(row.Red, k))
		})
		testkit.Must(t, err)
		if got != row.Found || !slices.Equal(asked, row.Asked) {
			t.Fatalf("case %d: found %d asking %v, want %d asking %v", i, got, asked, row.Found, row.Asked)
		}
	}
}
