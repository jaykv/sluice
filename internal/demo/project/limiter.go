// Package limiter decides who may go. This demo project is one file, checked by sluice itself,
// so the demo needs no compiler.
package limiter

// A key's whole state is one integer, tat: the tick at which its bucket is full again.

// Owed is how many ticks are left until the bucket is full.
func Owed(tat, now int) int {
	return max(tat-now, 0)
}

// Admit says whether one more request may go.
//
// interval is ticks per request. limit is interval times the burst size.
func Admit(tat, now, interval, limit int) bool {
	return Owed(tat, now)+interval <= limit
}

// Next is the key's state after a request that was admitted.
func Next(tat, now, interval int) int {
	return max(tat, now) + interval
}
