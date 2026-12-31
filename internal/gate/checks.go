// Package gate decides whether one exact commit is good: by running checks on this machine, or by
// asking GitHub Actions to run them on three systems.
package gate

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/proc"
	"github.com/jaykv/sluice/internal/remote"
)

// Outcome of one check.
type Outcome struct {
	Name string
	OK   bool
	Work int
	Note string
	Out  string
}

// Judge passes a check only if it exits 0 and proves it did something. A test run that collected
// no tests, or a tool that silently skipped, reports no work and fails.
func Judge(check config.Check, result proc.Result) (Outcome, error) {
	pattern, err := regexp.Compile("(?m)" + check.Work)
	if err != nil {
		return Outcome{}, fmt.Errorf("check %q: %w", check.Name, err)
	}
	counts := pattern.FindAllStringSubmatch(result.Out, -1)
	work := 0
	for _, count := range counts {
		amount := 1
		if len(count) > 1 {
			if amount, err = strconv.Atoi(count[1]); err != nil {
				return Outcome{}, fmt.Errorf("check %q: work found %q, which is no number", check.Name, count[1])
			}
		}
		work += amount
	}
	outcome := Outcome{Name: check.Name, Work: work, Out: result.Out}
	switch {
	case result.TimedOut:
		outcome.Note = "timed out"
	case result.Code != 0:
		outcome.Note = fmt.Sprintf("exit %d", result.Code)
	case len(counts) == 0:
		outcome.Note = "reported no work: failing closed"
	case work < check.MinWork:
		outcome.Note = fmt.Sprintf("did %d of at least %d: failing closed", work, check.MinWork)
	default:
		outcome.OK, outcome.Note = true, "ok"
	}
	return outcome, nil
}

// Run runs the checks in dir, or only the ones named, and hands each outcome to report in config
// order. When gate.parallel is set, quick checks run concurrently first, then the remaining checks
// run concurrently.
func Run(cfg *config.Config, dir, base string, only []string, report func(Outcome)) error {
	for _, name := range only {
		if !slices.ContainsFunc(cfg.Gate.Checks, named(name)) {
			return fmt.Errorf("no check called %q", name)
		}
	}
	var selected []config.Check
	for _, check := range cfg.Gate.Checks {
		if len(only) == 0 || slices.Contains(only, check.Name) {
			selected = append(selected, check)
		}
	}
	limit := time.Duration(cfg.Gate.TimeoutMinutes) * time.Minute
	if !cfg.Gate.Parallel || len(selected) <= 1 {
		for _, check := range selected {
			outcome, err := Judge(check, proc.Run(proc.Fill(check.Run, "base", base), dir, nil, limit, ""))
			if err != nil {
				return err
			}
			report(outcome)
		}
		return nil
	}
	var fast, slow []int
	for i, check := range selected {
		if slices.Contains(cfg.Flow.Quick, check.Name) {
			fast = append(fast, i)
		} else {
			slow = append(slow, i)
		}
	}
	outcomes := make([]Outcome, len(selected))
	errs := make([]error, len(selected))
	runTier := func(indices []int) {
		var wg sync.WaitGroup
		for _, idx := range indices {
			wg.Go(func() {
				check := selected[idx]
				outcomes[idx], errs[idx] = Judge(check, proc.Run(proc.Fill(check.Run, "base", base), dir, nil, limit, ""))
			})
		}
		wg.Wait()
	}
	runTier(fast)
	runTier(slow)
	for i := range selected {
		if errs[i] != nil {
			return errs[i]
		}
		report(outcomes[i])
	}
	return nil
}

func named(name string) func(config.Check) bool {
	return func(check config.Check) bool { return check.Name == name }
}

// Exact refuses to test anything but this commit, untouched.
func Exact(repo git.Repo, sha string) error {
	head, err := repo.Head()
	if err != nil {
		return err
	}
	if head != sha {
		return fmt.Errorf("asked to gate %s but HEAD is %s", sha, head)
	}
	dirty, err := repo.Run("status", "--porcelain")
	if err != nil {
		return err
	}
	if dirty != "" {
		return fmt.Errorf("the tree differs from %s:\n%s", sha, dirty)
	}
	return nil
}

// MergeBase is where HEAD left main.
func MergeBase(repo git.Repo, config config.Queue) (string, error) {
	places := []string{"refs/remotes/" + config.Remote + "/" + config.Main, remote.Seen + config.Main, config.Main}
	for _, ref := range places {
		if repo.OK("rev-parse", "--verify", "--quiet", ref) {
			return repo.Run("merge-base", ref, "HEAD")
		}
	}
	return "", fmt.Errorf("cannot find %s to compare with, looked for %s", config.Main, strings.Join(places, ", "))
}

// VerifyPinned checks that no gate check defined at base was removed or had its min_work lowered.
func VerifyPinned(repo git.Repo, base string, current *config.Config) error {
	if base == "" {
		return nil
	}
	code, text, _ := repo.Raw("", "show", base+":sluice.toml")
	if code != 0 {
		return nil
	}
	prev, err := config.Parse(text, current.Root)
	if err != nil {
		return nil
	}
	now := map[string]config.Check{}
	for _, c := range current.Gate.Checks {
		now[c.Name] = c
	}
	for _, old := range prev.Gate.Checks {
		cur, ok := now[old.Name]
		if !ok {
			return fmt.Errorf("gate check %q from base %s was removed", old.Name, base[:min(12, len(base))])
		}
		if cur.MinWork < old.MinWork {
			return fmt.Errorf("gate check %q lowered min_work from %d to %d", old.Name, old.MinWork, cur.MinWork)
		}
	}
	return nil
}
