package flow

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jaykv/sluice/internal/testkit"
)

// The test binary plays the repros, so nothing else has to be installed.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "repro" {
		switch os.Args[2] {
		case "bug":
			os.Exit(1)
		case "broken":
			os.Exit(2)
		case "flaky":
			if _, err := os.Stat("ran"); err == nil {
				os.Exit(0)
			}
			os.WriteFile("ran", nil, 0o644)
			os.Exit(1)
		case "file":
			if text, err := os.ReadFile(filepath.Join("deep", "r.txt")); err == nil && string(text) == "x" {
				os.Exit(1)
			}
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func repro(kind string) Repro {
	return Repro{Title: "t", Files: map[string]string{"deep/r.txt": "x"}, Run: []string{"{sluice}", "repro", kind}}
}

func TestOnlyExit1TwiceShowsABug(t *testing.T) {
	for kind, want := range map[string]bool{"bug": true, "file": true, "fine": false, "broken": false, "flaky": false} {
		testkit.Same(t, kind, Confirmed(repro(kind), t.TempDir(), time.Minute), want)
	}
	testkit.Same(t, "no command", Confirmed(Repro{Title: "t"}, t.TempDir(), time.Minute), false)
}

func TestAReproCannotWriteOutsideItsCopy(t *testing.T) {
	space := t.TempDir()
	dir := filepath.Join(space, "tree")
	testkit.Must(t, os.Mkdir(dir, 0o755))
	bad := repro("bug")
	bad.Files = map[string]string{"../escaped.txt": "x"}
	testkit.Same(t, "confirmed", Confirmed(bad, dir, time.Minute), false)
	if _, err := os.Stat(filepath.Join(space, "escaped.txt")); err == nil {
		t.Error("it wrote outside")
	}
}

func TestReadsReviewsAsRecorded(t *testing.T) {
	for _, row := range testkit.Recorded[struct {
		Text   string
		Review *struct {
			Prefer   *string
			Findings map[string][][3]any
		}
	}](t, "replies") {
		got := ParseReview(row.Text, []string{"X", "Y"})
		if row.Review == nil || got == nil {
			if (row.Review == nil) != (got == nil) {
				t.Errorf("%s: got %+v, want %+v", row.Text, got, row.Review)
			}
			continue
		}
		prefer := ""
		if row.Review.Prefer != nil {
			prefer = *row.Review.Prefer
		}
		testkit.Same(t, row.Text, got.Prefer, prefer)
		for label, want := range row.Review.Findings {
			testkit.Same(t, row.Text+" "+label, len(got.Findings[label]), len(want))
			for i, one := range want {
				testkit.Same(t, "title", got.Findings[label][i].Title, one[0])
				testkit.Same(t, "files", len(got.Findings[label][i].Files), len(one[1].(map[string]any)))
				testkit.Same(t, "command", len(got.Findings[label][i].Run), len(one[2].([]any)))
			}
		}
	}
}

func TestSpotsSignaturesAsRecorded(t *testing.T) {
	for _, row := range testkit.Recorded[struct {
		Line   string
		Signed bool
	}](t, "signature") {
		testkit.Same(t, row.Line, Signature.MatchString(row.Line), row.Signed)
	}
}

func TestLoadTask(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		testkit.Must(t, os.WriteFile(path, []byte(text), 0o644))
		return path
	}
	const good = "title=\"t\"\nproject=\"feature\"\ngoal=\"g\"\ndone_when=[\"d\"]\n"
	task, err := LoadTask(write("ok-task.toml", good))
	testkit.Must(t, err)
	testkit.Same(t, "task", task, Task{"ok-task", "t", "feature", "g", []string{"d"}, 1})
	for what, path := range map[string]string{
		"nothing in it": write("a.toml", ""),
		"a typo":        write("b.toml", good+"priorty=1\n"),
		"a bad name":    write("Bad Name.toml", good),
		"no such file":  filepath.Join(dir, "c.toml"),
	} {
		if _, err := LoadTask(path); err == nil {
			t.Errorf("%s: loaded", what)
		}
	}
}

func TestOurTasks(t *testing.T) {
	for _, pattern := range []string{"tasks/*.toml", "template/tasks/*.toml"} {
		paths, _ := filepath.Glob(filepath.Join(testkit.Root(), pattern))
		if len(paths) == 0 {
			t.Errorf("nothing in %s", pattern)
		}
		for _, path := range paths {
			task, err := LoadTask(path)
			testkit.Must(t, err)
			if _, known := testkit.Config(t).Projects[task.Project]; !known {
				t.Error(fmt.Sprintf("%s: no project %s", path, task.Project))
			}
		}
	}
}
