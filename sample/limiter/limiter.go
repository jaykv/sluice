package limiter

import (
	"errors"
	"iter"
)

// Limiter admits at most burst requests at once, refilling one every interval ticks, per key.
// Many callers may share one store.
type Limiter struct {
	store    Store
	interval int
	limit    int
}

func New(store Store, interval, burst int) (*Limiter, error) {
	if interval < 1 || burst < 1 {
		return nil, errors.New("interval and burst must be at least 1")
	}
	return &Limiter{store, interval, interval * burst}, nil
}

// steps yields wherever another caller may run, and leaves its answer in allowed.
func (l *Limiter) steps(key string, now int, allowed *bool) iter.Seq[string] {
	return func(yield func(string) bool) {
		for {
			var old *int
			state := now // a key never seen has a full bucket
			if tat, found := l.store.Get(key); found {
				old, state = &tat, tat
			}
			if !yield("read") {
				return
			}
			ok, next := Decide(state, now, l.interval, l.limit)
			if !ok || l.store.Swap(key, old, &next) {
				*allowed = ok
				return
			}
		}
	}
}

// Allow says whether to admit one request now.
func (l *Limiter) Allow(key string, now int) bool {
	allowed := false // equivalent: steps always sets it
	for range l.steps(key, now, &allowed) {
	}
	return allowed
}

// RetryAfter is how many ticks until Allow would say yes. 0 means now.
func (l *Limiter) RetryAfter(key string, now int) int {
	tat, found := l.store.Get(key)
	if !found {
		return 0
	}
	return RetryAfter(tat, now, l.interval, l.limit)
}

// Sweep forgets keys whose bucket is full, since absent and full decide alike (proved). It gives
// the number of keys forgotten.
//
// slack is the longest a call to Allow may take, clock read to write. Without it a slow caller
// whose now is already old finds the key missing and gets a burst it had spent.
func (l *Limiter) Sweep(keys []string, now, slack int) int {
	gone := 0
	for _, key := range keys {
		tat, found := l.store.Get(key)
		if found && tat <= now-slack && l.store.Swap(key, &tat, nil) {
			gone++
		}
	}
	return gone
}
