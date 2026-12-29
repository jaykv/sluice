package queue

import (
	"errors"
	"fmt"
)

// Verdict is what the gate says about one exact commit.
type Verdict string

const (
	Green Verdict = "green"
	Red   Verdict = "red"
	// Unknown means the gate did not answer. Never treated as green, never blamed on a change.
	Unknown Verdict = "error"
)

// ErrNoVerdict means the gate was silent, so nothing may land and nobody may be blamed.
var ErrNoVerdict = errors.New("no verdict")

// Probe picks the next prefix to gate. It is proved in proofs/queue.toml: it always lands strictly
// inside the open interval, and always at least halves it. FirstRed relies on both.
func Probe(low, high int) int {
	return low + (high-low)/2
}

// FirstRed finds the boundary between a green prefix and a red one in O(log N) gate runs: a red k
// in 1..count, given that prefix 0 is green and prefix count is red.
//
// The result is a real boundary even when changes interact: prefix k-1 was seen green (or is the
// base) and prefix k was seen red.
func FirstRed(count int, verdictOf func(prefix int) Verdict) (int, error) {
	if count < 1 {
		return 0, errors.New("bisect needs at least one change")
	}
	low, high := 0, count
	for high-low > 1 {
		middle := Probe(low, high)
		switch verdictOf(middle) {
		case Green:
			low = middle
		case Red:
			high = middle
		default:
			return 0, fmt.Errorf("%w for prefix %d", ErrNoVerdict, middle)
		}
	}
	return high, nil
}
