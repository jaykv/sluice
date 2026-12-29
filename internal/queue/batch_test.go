package queue

import (
	"testing"

	"github.com/jaykv/sluice/internal/testkit"
)

var core = []string{"core/*"}

func sub(id string, priority int, isCore bool) Submission {
	path := "app/x"
	if isCore {
		path = "core/x"
	}
	return Submission{ID: id, SHA: "sha-" + id, Project: "feature", Paths: []string{path}, Priority: priority}
}

func ids(batch []Submission) string {
	out := ""
	for _, s := range batch {
		out += s.ID
	}
	return out
}

func TestPlan(t *testing.T) {
	plain := func(names string) (all []Submission) {
		for _, name := range names {
			all = append(all, sub(string(name), 1, false))
		}
		return all
	}
	for _, c := range []struct {
		what    string
		waiting []Submission
		most    int
		want    string
	}{
		{"the oldest up to the limit", plain("abcd"), 3, "abc"},
		{"fewer than the limit", plain("a"), 3, "a"},
		{"a limit of one", plain("ab"), 1, "a"},
		{"core lands alone", []Submission{sub("c", 1, true), sub("a", 1, false)}, 3, "c"},
		{"core is not skipped over", []Submission{sub("a", 1, false), sub("c", 1, true), sub("b", 1, false)}, 3, "a"},
		{"urgent first, then arrival order",
			[]Submission{sub("a", 1, false), sub("b", 0, false), sub("c", 1, false), sub("d", 0, false)}, 3, "bda"},
		{"nothing waiting", nil, 3, ""},
	} {
		testkit.Same(t, c.what, ids(Plan(c.waiting, core, c.most)), c.want)
	}
}

func TestTouches(t *testing.T) {
	for _, c := range []struct {
		path, glob string
		want       bool
	}{
		{"core/a/b.go", "core/*", true}, {"app/core/b.go", "core/*", false}, {"a.go", "a.go", true},
		{"axgo", "a.go", false}, {"a.gox", "a.go", false}, {"x/a.go", "*.go", true}, {"a+b", "a+b", true},
	} {
		testkit.Same(t, c.path+" in "+c.glob, Touches([]string{"other", c.path}, []string{"none", c.glob}), c.want)
	}
}

func TestPlansAsRecorded(t *testing.T) {
	for i, row := range testkit.Recorded[struct {
		Waiting [][3]any
		Max     int
		Batch   []string
	}](t, "plan") {
		var waiting []Submission
		for _, w := range row.Waiting {
			waiting = append(waiting, Submission{ID: w[0].(string), Priority: int(w[1].(float64)), Paths: []string{w[2].(string)}})
		}
		want := ""
		for _, id := range row.Batch {
			want += id
		}
		if got := ids(Plan(waiting, core, row.Max)); got != want {
			t.Fatalf("case %d: got %q, want %q", i, got, want)
		}
	}
}
