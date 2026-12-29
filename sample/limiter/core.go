// Package limiter is a small rate limiter: the project the factory works on in this repository.
// Replace it with yours.
package limiter

// The arithmetic of the limiter (GCRA): pure integer functions, proved in proofs/limiter.toml.
//
// A key's whole state is one integer, tat: the tick at which its bucket is full again. Using
// integers means no refill is ever lost to rounding.

// Decide says whether to admit one request, and the key's next state.
//
// interval is ticks per request. limit is interval times the burst size.
func Decide(tat, now, interval, limit int) (allowed bool, next int) {
	after := max(tat, now) + interval
	if after-now > limit {
		return false, tat
	}
	return true, after
}

// RetryAfter is how many ticks until Decide would say yes. 0 means now.
func RetryAfter(tat, now, interval, limit int) int {
	return max(0, tat+interval-limit-now)
}
