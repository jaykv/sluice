package limiter

import (
	"fmt"
	"iter"
	"math"
	"runtime"
	"slices"
	"testing"

	"github.com/jaykv/sluice/internal/sim"
	"github.com/jaykv/sluice/internal/testkit"
)

func check[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func fresh(t *testing.T) (*Limiter, *MemoryStore) {
	t.Helper()
	store := &MemoryStore{}
	limiter, err := New(store, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	return limiter, store
}

func TestDecide(t *testing.T) {
	for _, c := range []struct {
		tat, now int
		allowed  bool
		next     int
	}{{0, 0, true, 10}, {20, 0, true, 30}, {21, 0, false, 21}, {5, 100, true, 110}} {
		allowed, next := Decide(c.tat, c.now, 10, 30)
		check(t, fmt.Sprintf("Decide(%d, %d) allowed", c.tat, c.now), allowed, c.allowed)
		check(t, fmt.Sprintf("Decide(%d, %d) next", c.tat, c.now), next, c.next)
	}
}

func TestRetryAfter(t *testing.T) {
	check(t, "a full wait", RetryAfter(30, 0, 10, 30), 10)
	check(t, "nearly there", RetryAfter(30, 9, 10, 30), 1)
	check(t, "just there", RetryAfter(30, 10, 10, 30), 0)
	check(t, "long ago", RetryAfter(0, 500, 10, 30), 0)
}

func TestBurstThenOnePerInterval(t *testing.T) {
	limiter, _ := fresh(t)
	for i := range 4 {
		check(t, fmt.Sprintf("request %d", i+1), limiter.Allow("k", 0), i < 3)
	}
	check(t, "wait", limiter.RetryAfter("k", 0), 10)
	check(t, "at 9", limiter.Allow("k", 9), false)
	check(t, "at 10", limiter.Allow("k", 10), true)
	check(t, "at 10 again", limiter.Allow("k", 10), false)
}

func TestKeysAreSeparate(t *testing.T) {
	limiter, _ := fresh(t)
	for range 3 {
		limiter.Allow("a", 0)
	}
	check(t, "b", limiter.Allow("b", 0), true)
	check(t, "never seen", limiter.RetryAfter("never seen", 0), 0)
}

func TestSweepForgetsOnlyFullBuckets(t *testing.T) {
	limiter, store := fresh(t)
	limiter.Allow("old", 0)
	limiter.Allow("new", 5)
	check(t, "too soon", limiter.Sweep([]string{"old"}, 11, 2), 0)
	check(t, "swept", limiter.Sweep([]string{"old", "new", "missing"}, 12, 2), 1)
	check(t, "left", fmt.Sprint(store.data), "map[new:15]")
	check(t, "at 14", limiter.Sweep([]string{"new"}, 14, 0), 0)
}

type loser struct{ *MemoryStore }

func (loser) Swap(string, *int, *int) bool { return false }

func TestSweepDoesNotCountALostRace(t *testing.T) {
	limiter, store := fresh(t)
	limiter.Allow("k", 0)
	limiter.store = loser{store}
	check(t, "swept", limiter.Sweep([]string{"k"}, 100, 0), 0)
}

func TestRefusesNonsense(t *testing.T) {
	for _, c := range [][2]int{{0, 1}, {1, 0}, {1, 1}} {
		_, err := New(&MemoryStore{}, c[0], c[1])
		check(t, fmt.Sprint(c), err == nil, c == [2]int{1, 1})
	}
}

func TestSwapComparesFirst(t *testing.T) {
	store := &MemoryStore{}
	one, two := 1, 2
	check(t, "absent to 1", store.Swap("k", nil, &one), true)
	check(t, "absent to 2", store.Swap("k", nil, &two), false)
	check(t, "2 to absent", store.Swap("k", &two, nil), false)
	check(t, "1 to 2", store.Swap("k", &one, &two), true)
	check(t, "2 to absent", store.Swap("k", &two, nil), true)
	_, found := store.Get("k")
	check(t, "still there", found, false)
}

// The first implementation of this limiter was in Python. This one has to decide alike.
func TestDecidesAsRecorded(t *testing.T) {
	for _, row := range testkit.Recorded[[7]any](t, "limiter") {
		n := func(i int) int { return int(row[i].(float64)) }
		allowed, next := Decide(n(0), n(1), n(2), n(3))
		wait := RetryAfter(n(0), n(1), n(2), n(3))
		check(t, fmt.Sprint(row), [3]any{allowed, next, wait}, [3]any{row[4], n(5), n(6)})
	}
}

func TestServesCallersAsRecorded(t *testing.T) {
	for i, row := range testkit.Recorded[struct {
		Interval, Burst int
		Steps           [][]any
	}](t, "callers") {
		limiter, err := New(&MemoryStore{}, row.Interval, row.Burst)
		testkit.Must(t, err)
		for n, step := range row.Steps {
			key, now, what := step[0].(string), int(step[1].(float64)), fmt.Sprintf("case %d, step %d", i, n)
			if key == "sweep" {
				check(t, what, limiter.Sweep([]string{"a", "b", "c"}, now, 2), int(step[2].(float64)))
				continue
			}
			check(t, what, limiter.Allow(key, now), step[2].(bool))
			check(t, what+" wait", limiter.RetryAfter(key, now), int(step[3].(float64)))
		}
	}
}

// racy is the classic mistake: read, decide, write, with no check that nothing changed.
type racy struct{ *MemoryStore }

func (r racy) Swap(key string, _, new *int) bool {
	var old *int
	if tat, found := r.Get(key); found {
		old = &tat
	}
	return r.MemoryStore.Swap(key, old, new)
}

// crowd has several callers and a sweeper share one key. A careless sweeper allows no slack.
func crowd(seed uint64, store Store, careful bool) *sim.Sim {
	s := sim.New(seed)
	limiter, _ := New(store, 10, 2)
	var admitted, running []int
	caller := func(yield func(string) bool) {
		for range 4 {
			now, allowed := s.Now, false
			running = append(running, now)
			for step := range limiter.steps("k", now, &allowed) {
				if !yield(step) {
					return
				}
			}
			if allowed {
				admitted = append(admitted, now)
			}
			at := slices.Index(running, now)
			running = slices.Delete(running, at, at+1)
			if !yield(fmt.Sprintf("asked at %d: %t", now, allowed)) {
				return
			}
		}
	}
	sweeper := func(yield func(string) bool) {
		for range 5 {
			slack := 0
			if careful && len(running) > 0 {
				slack = s.Now - slices.Min(running)
			}
			if !yield(fmt.Sprintf("swept %d", limiter.Sweep([]string{"k"}, s.Now, slack))) {
				return
			}
		}
	}
	s.Invariants = append(s.Invariants, func() string {
		times := slices.Sorted(slices.Values(admitted))
		for i, start := range times {
			for j := i; j < len(times); j++ {
				if j-i+1 > 2+(times[j]-start)/10 {
					return fmt.Sprintf("%d admitted in %d ticks", j-i+1, times[j]-start)
				}
			}
		}
		return ""
	})
	for n := range 4 {
		s.Spawn(fmt.Sprintf("caller-%d", n), iter.Seq[string](caller))
	}
	s.Spawn("sweeper", sweeper)
	return s
}

func failingSeed(build func(seed uint64) *sim.Sim) (uint64, bool) {
	for seed := range uint64(300) {
		if _, err := build(seed).Run(10_000); err != nil {
			return seed, true
		}
	}
	return 0, false
}

func TestTheLimitHoldsUnderEverySchedule(t *testing.T) {
	if _, err := sim.Explore(300, func(seed uint64) *sim.Sim { return crowd(seed, &MemoryStore{}, true) }); err != nil {
		t.Fatal(err)
	}
}

func TestTheSimulatorCatchesTheClassicRaceAndReplaysIt(t *testing.T) {
	build := func(seed uint64) *sim.Sim { return crowd(seed, racy{&MemoryStore{}}, true) }
	seed, found := failingSeed(build)
	if !found {
		t.Fatal("no seed shows the race")
	}
	first, second := build(seed), build(seed)
	_, one := first.Run(10_000)
	_, two := second.Run(10_000)
	if one == nil || two == nil || one.Error() != two.Error() || first.Digest() != second.Digest() {
		t.Errorf("seed %d did not replay: %v, then %v", seed, one, two)
	}
}

// Found by the simulator in the first version of Sweep.
func TestSweepingWithNoSlackIsARealBug(t *testing.T) {
	if _, found := failingSeed(func(seed uint64) *sim.Sim { return crowd(seed, &MemoryStore{}, false) }); !found {
		t.Error("no seed shows the bug")
	}
}

// TestBenchWork is what the benchmark counts. It logs what the statement counter cannot see.
func TestBenchWork(t *testing.T) {
	keys := make([]string, 200)
	for i := range keys {
		keys[i] = fmt.Sprintf("user-%d", i)
	}
	work := func() {
		limiter, _ := New(&MemoryStore{}, 10, 3)
		for now := range 25 {
			for _, key := range keys {
				limiter.Allow(key, now)
			}
		}
		limiter.Sweep(keys, 25, 0)
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	allocs, bytes := uint64(math.MaxUint64), uint64(math.MaxUint64)
	for range 5 { // the least of a few runs, without what the runtime does in between
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		work()
		runtime.ReadMemStats(&after)
		allocs = min(allocs, after.Mallocs-before.Mallocs)
		bytes = min(bytes, after.TotalAlloc-before.TotalAlloc)
	}
	t.Logf("counter allocs %d", allocs)
	t.Logf("counter bytes %d", bytes)
}
