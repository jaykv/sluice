// Package bench is interleaved A/B benchmarks: base, change, change, base.
//
// A run is a command that prints one line of JSON counters, lower is better. Counting work
// (statements, allocations) instead of timing it makes a 2% regression visible on a noisy CI
// machine. The A B B A order cancels slow drift for any counter that still has noise in it.
package bench

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/proc"
)

type Counters = map[string]float64

func Order(rounds int) string { return strings.Repeat("ABBA", rounds) }

func measure(cmd []string, dir string) (Counters, error) {
	result := proc.Run(proc.Fill(cmd), dir, nil, 5*time.Minute, "")
	if result.Code != 0 {
		return nil, fmt.Errorf("benchmark failed in %s:\n%s", dir, result.Out)
	}
	lines := strings.Split(strings.TrimSpace(result.Out), "\n")
	var counters Counters
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &counters); err != nil {
		return nil, fmt.Errorf("the last line of the benchmark is not JSON counters: %w", err)
	}
	return counters, nil
}

func median(runs []Counters, name string) (float64, bool) {
	var values []float64
	for _, run := range runs {
		if value, ok := run[name]; ok {
			values = append(values, value)
		}
	}
	if len(values) == 0 {
		return 0, false
	}
	slices.Sort(values)
	middle := len(values) / 2
	if len(values)%2 == 1 {
		return values[middle], true
	}
	return (values[middle-1] + values[middle]) / 2, true
}

func in(runs []Counters, name string) bool {
	return !slices.ContainsFunc(runs, func(run Counters) bool { _, ok := run[name]; return !ok })
}

// Regressions are the counters that got worse by more than their tolerance. One that vanished
// counts.
func Regressions(base, change []Counters, tolerance map[string]float64) []string {
	var found []string
	for _, name := range slices.Sorted(maps.Keys(tolerance)) {
		if !in(change, name) {
			found = append(found, name+" is no longer reported")
			continue
		}
		if len(base) == 0 || !in(base, name) {
			continue // a new counter: this change sets its baseline
		}
		before, _ := median(base, name)
		after, _ := median(change, name)
		if allowed := tolerance[name]; after > before*(1+allowed) {
			growth := "from zero"
			if before != 0 {
				growth = fmt.Sprintf("%+.1f%%", (after/before-1)*100)
			}
			found = append(found, fmt.Sprintf("%s %g to %g (%s, allowed %.1f%%)", name, before, after, growth, allowed*100))
		}
	}
	return found
}

// Report of every configured case.
type Report struct {
	Runs     int
	Problems []string
	Lines    []string
}

// Compare measures the project as it stands against base.
func Compare(settings *config.Config, base string) (Report, error) {
	var report Report
	err := git.Scratch(func(space string) error {
		before := filepath.Join(space, "base")
		if err := (git.Repo{Root: settings.Root}).Export(base, before); err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(settings.Bench.Cases)) {
			sequence := Order(settings.Bench.Rounds)
			if !knows(before, name) {
				sequence = "BB"
				report.Lines = append(report.Lines, name+": no baseline, this commit becomes it")
			}
			sides := map[rune][]Counters{}
			for _, side := range sequence {
				dir := settings.Root
				if side == 'A' {
					dir = before
				}
				counters, err := measure(settings.Bench.Cases[name], dir)
				if err != nil {
					return err
				}
				sides[side] = append(sides[side], counters)
				report.Runs++
			}
			for _, problem := range Regressions(sides['A'], sides['B'], settings.Bench.Tolerance) {
				report.Problems = append(report.Problems, name+": "+problem)
			}
			for _, counter := range slices.Sorted(maps.Keys(sides['B'][0])) {
				was := "none"
				if value, ok := median(sides['A'], counter); ok {
					was = fmt.Sprintf("%g", value)
				}
				is, _ := median(sides['B'], counter)
				report.Lines = append(report.Lines, fmt.Sprintf("%s: %s %s to %g", name, counter, was, is))
			}
		}
		return nil
	})
	return report, err
}

// knows says whether the project in dir already had this benchmark. A base that did must be
// measured: failing to is an error, never a missing baseline.
func knows(dir, name string) bool {
	if _, err := os.Stat(filepath.Join(dir, "sluice.toml")); err != nil {
		return false
	}
	old, err := config.Load(dir)
	if err != nil {
		return false // from before this version of sluice.toml
	}
	_, known := old.Bench.Cases[name]
	return known
}

var (
	block   = regexp.MustCompile(`(?m)^\S+:\d+\.\d+,\d+\.\d+ (\d+) (\d+)$`)
	counter = regexp.MustCompile(`(?m)^\s*(?:\S+\.go:\d+: )?counter (\w+) (\S+)$`)
)

// GoCounters runs one Go test and counts its work: every statement executed, from the coverage
// tool, which is exact and repeatable on every system. The test can log more counters as lines
// that read `counter name value`.
func GoCounters(dir, pkg, test string) (Counters, error) {
	counters := Counters{}
	err := git.Scratch(func(space string) error {
		profile := filepath.Join(space, "profile")
		cmd := []string{"go", "test", "-count=1", "-v", "-run", "^" + test + "$", "-covermode=count",
			"-coverprofile=" + profile, pkg}
		result := proc.Run(cmd, dir, nil, 5*time.Minute, "")
		if result.Code != 0 || !strings.Contains(result.Out, "--- PASS: "+test) {
			return fmt.Errorf("%s did not run and pass:\n%s", test, result.Out)
		}
		text, err := os.ReadFile(profile)
		if err != nil {
			return err
		}
		for _, m := range block.FindAllStringSubmatch(strings.ReplaceAll(string(text), "\r\n", "\n"), -1) {
			statements, _ := strconv.ParseFloat(m[1], 64)
			times, _ := strconv.ParseFloat(m[2], 64)
			counters["statements"] += statements * times
		}
		for _, m := range counter.FindAllStringSubmatch(result.Out, -1) {
			value, err := strconv.ParseFloat(m[2], 64)
			if err != nil {
				return fmt.Errorf("counter %s is not a number: %s", m[1], m[2])
			}
			counters[m[1]] = value
		}
		return nil
	})
	return counters, err
}
