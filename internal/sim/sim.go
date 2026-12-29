// Package sim is deterministic simulation. One seed fixes every interleaving, delay and fault.
//
// Actors yield wherever another actor could run. The scheduler picks the next one from a seeded
// generator, so a failing seed replays the same run, byte for byte. No goroutine ever races.
package sim

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"iter"
	"math/rand/v2"
	"slices"
	"strings"
)

// Actor does one step between yields. When yield returns false it was killed: return at once.
type Actor = iter.Seq[string]

type running struct {
	next func() (string, bool)
	stop func()
}

// Sim is one simulated run. Make one with New.
type Sim struct {
	Seed uint64
	Now  int
	Dice *rand.Rand
	// Invariants run after every step. Each returns what is broken, or "".
	Invariants []func() string
	trace      []string
	actors     map[string]running
}

func New(seed uint64) *Sim {
	return &Sim{Seed: seed, Dice: rand.New(rand.NewPCG(seed, 0)), actors: map[string]running{}}
}

func (s *Sim) Spawn(name string, actor Actor) {
	next, stop := iter.Pull(actor)
	s.actors[name] = running{next, stop}
}

func (s *Sim) log(format string, args ...any) {
	s.trace = append(s.trace, fmt.Sprintf("%d ", s.Now)+fmt.Sprintf(format, args...))
}

// Run steps until every actor finishes. It returns the number of steps, or what broke.
func (s *Sim) Run(maxSteps int) (int, error) {
	defer func() {
		for _, actor := range s.actors {
			actor.stop()
		}
	}()
	steps := 0
	for len(s.actors) > 0 {
		if steps == maxSteps {
			return steps, fmt.Errorf("seed %d: not finished after %d steps", s.Seed, maxSteps)
		}
		steps++
		s.Now += s.Dice.IntN(3)
		names := make([]string, 0, len(s.actors))
		for name := range s.actors {
			names = append(names, name)
		}
		slices.Sort(names) // map order is random, the schedule must not be
		name := names[s.Dice.IntN(len(names))]
		if step, more := s.actors[name].next(); more {
			s.log("%s %s", name, step)
		} else {
			delete(s.actors, name)
			s.log("%s done", name)
		}
		for _, invariant := range s.Invariants {
			if broken := invariant(); broken != "" {
				return steps, fmt.Errorf("seed %d, step %d: %s", s.Seed, steps, broken)
			}
		}
	}
	return steps, nil
}

// Digest identifies everything that happened.
func (s *Sim) Digest() string {
	sum := sha256.Sum256([]byte(strings.Join(s.trace, "\n")))
	return hex.EncodeToString(sum[:])
}

// Explore runs seeds 0 up to count. It returns the total number of steps, or the first failure.
func Explore(count uint64, build func(seed uint64) *Sim) (int, error) {
	total := 0
	for seed := range count {
		steps, err := build(seed).Run(10_000)
		if err != nil {
			return total, err
		}
		total += steps
	}
	return total, nil
}
