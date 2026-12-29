package bench

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/testkit"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "count" { // a benchmark that reports what is in a file
		text, err := os.ReadFile(os.Args[2])
		if err != nil {
			os.Exit(1)
		}
		fmt.Printf("warming up\n%s\n", strings.TrimSpace(string(text)))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestInterleaves(t *testing.T) { testkit.Same(t, "two rounds", Order(2), "ABBAABBA") }

// The wording of numbers differs a little between the two, so this compares the verdicts.
func TestJudgesAsRecorded(t *testing.T) {
	counter := regexp.MustCompile(`^(\w+) (is no longer|\S+ to)`)
	names := func(problems []string) string {
		found := map[string]string{}
		for _, problem := range problems {
			m := counter.FindStringSubmatch(problem)
			found[m[1]] = strings.TrimLeft(m[2], "0123456789. ")
		}
		return fmt.Sprint(found)
	}
	for i, row := range testkit.Recorded[struct {
		Base, Change []Counters
		Problems     []string
	}](t, "bench") {
		got := Regressions(row.Base, row.Change, map[string]float64{"ops": 0.02, "bytes": 0.05})
		testkit.Same(t, fmt.Sprintf("case %d", i), names(got), names(row.Problems))
	}
}

func TestSaysWhatGotWorse(t *testing.T) {
	got := Regressions([]Counters{{"ops": 100}}, []Counters{{"ops": 103}}, map[string]float64{"ops": 0.02})
	testkit.Same(t, "problem", got, []string{"ops 100 to 103 (+3.0%, allowed 2.0%)"})
}

func TestCompare(t *testing.T) {
	text, err := os.ReadFile(filepath.Join(testkit.Root(), "sluice.toml"))
	testkit.Must(t, err)
	at := strings.Index(string(text), "[bench.cases]")
	end := strings.Index(string(text), "[evals]")
	ours := string(text[:at]) + "[bench.cases]\nwork = [\"{sluice}\", \"count\", \"counters\"]\n\n" + string(text[end:])
	count := func(n int) string { return fmt.Sprintf(`{"statements": %d, "allocs": 5, "bytes": 5}`, n) }
	repo := testkit.Repo(t, map[string]string{"sluice.toml": strings.Replace(ours, "work =", "older =", 1), "counters": count(1)})
	compare := func() (Report, error) {
		settings, err := config.Load(repo.Root)
		testkit.Must(t, err)
		return Compare(settings, "HEAD~1")
	}

	testkit.Save(t, repo, map[string]string{"sluice.toml": ours, "counters": count(100)})
	report, err := compare()
	testkit.Must(t, err)
	testkit.Same(t, "a new benchmark has no baseline", [2]int{report.Runs, len(report.Problems)}, [2]int{2, 0})

	testkit.Save(t, repo, map[string]string{"counters": count(110)})
	report, err = compare()
	testkit.Must(t, err)
	testkit.Same(t, "runs", report.Runs, 4)
	testkit.Same(t, "problems", report.Problems, []string{"work: statements 100 to 110 (+10.0%, allowed 2.0%)"})

	testkit.Save(t, repo, map[string]string{"counters": count(90)})
	report, err = compare()
	testkit.Must(t, err)
	testkit.Same(t, "a gain", len(report.Problems), 0)

	testkit.Save(t, repo, map[string]string{"counters": "not counters"})
	if _, err := compare(); err == nil {
		t.Error("took anything for counters")
	}
}

func TestGoCounters(t *testing.T) {
	got, err := GoCounters(testkit.Root(), "./sample/limiter", "TestBenchWork")
	testkit.Must(t, err)
	again, err := GoCounters(testkit.Root(), "./sample/limiter", "TestBenchWork")
	testkit.Must(t, err)
	for _, name := range []string{"statements", "allocs", "bytes"} {
		if got[name] < 100 {
			t.Errorf("%s = %v", name, got[name])
		}
	}
	testkit.Same(t, "statements, twice", got["statements"], again["statements"])
	if _, err := GoCounters(testkit.Root(), "./sample/limiter", "TestNoSuchThing"); err == nil {
		t.Error("counted a test that does not exist")
	}
}
