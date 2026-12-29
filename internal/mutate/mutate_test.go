package mutate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/testkit"
)

func planted(t *testing.T, body string, lines map[int]bool) []string {
	t.Helper()
	const before, after = "package p\n\nvar _ = ", "\n"
	source := before + body + after
	found, err := Mutants("x.go", source, lines)
	testkit.Must(t, err)
	var out []string
	for _, m := range found {
		out = append(out, m.Apply(source)[len(before):len(m.Apply(source))-len(after)])
	}
	return out
}

func TestEveryOperator(t *testing.T) {
	for source, want := range map[string][]string{
		"a < b": {"a <= b"}, "a == b": {"a != b"}, "a >= b": {"a > b"},
		"a + b": {"a - b"}, "a / b": {"a * b"}, "a && b": {"a || b"}, "!a": {"a"}, "true": {"false"},
		"7": {"8"}, "min(a, b)": {"max(a, b)"}, "f(a)": nil, `"text"`: nil, "a < b+1": {"a <= b+1", "a < b-1", "a < b+2"},
		"[]int{}": nil,
	} {
		testkit.Same(t, source, planted(t, source, nil), want)
	}
}

func mutantsOf(t *testing.T, source string) []string {
	t.Helper()
	found, err := Mutants("x.go", source, nil)
	testkit.Must(t, err)
	var out []string
	for _, m := range found {
		out = append(out, m.What)
	}
	return out
}

func TestStatements(t *testing.T) {
	for source, want := range map[string][]string{
		"func f() (int, error) { return x, e }":      {"returned 0", "returned nil"},
		"func f() (a, b bool) { return x, y }":       {"returned false", "returned false"},
		"func f() int { return 0 }":                  {"0 to 1"},
		"func f() T { return x }":                    nil,
		"func f() (int, error) { return g() }":       nil,
		"func f() { x += y; n++ }":                   {"+= to -=", "++ to --"},
		"func f() { g(func() string { return x }) }": {`returned ""`},
		"type T [4]int":                              {"4 to 5"},
		"type T struct { a [4]int }":                 nil,
	} {
		testkit.Same(t, source, mutantsOf(t, "package p\n\n"+source+"\n"), want)
	}
}

func TestOnlyTheLinesAskedFor(t *testing.T) {
	testkit.Same(t, "line 4", planted(t, "a +\nb*c", map[int]bool{4: true}), []string{"a -\nb*c", "a +\nb+c"})
	testkit.Same(t, "line 9", planted(t, "a + b", map[int]bool{9: true}), []string(nil))
}

func TestAnExcuseNeedsAReason(t *testing.T) {
	testkit.Same(t, "excused", planted(t, "a + b // equivalent: b is 0", nil), []string(nil))
	testkit.Same(t, "no reason", len(planted(t, "a + b // equivalent:", nil)), 1)
	testkit.Same(t, "listed", Excused("x\ny // equivalent: why not\n"), map[int]string{2: "why not"})
}

func TestChangedLines(t *testing.T) {
	repo := testkit.Repo(t, map[string]string{"x": "1\n2\n3\n4\n"})
	base := testkit.Git(t, repo, "rev-parse", "HEAD")
	testkit.Save(t, repo, map[string]string{"x": "1\nB\n3\n4\n5\n6\n"})
	got, err := ChangedLines(repo, base, "x")
	testkit.Must(t, err)
	testkit.Same(t, "since base", got, map[int]bool{2: true, 5: true, 6: true})
	got, err = ChangedLines(repo, "HEAD", "x")
	testkit.Must(t, err)
	testkit.Same(t, "since now", got, map[int]bool{})
}

const code = "package m\n\nfunc Less(a, b int) bool {\n\treturn a < b\n}\n\nfunc Text() string {\n\treturn \"a\" + \"b\"\n}\n"

// project is a small Go module whose tests are as strong as asked.
func project(t *testing.T, test string) *config.Config {
	t.Helper()
	repo := testkit.Repo(t, map[string]string{
		"go.mod": "module m\n\ngo 1.25\n", "m.go": code,
		"m_test.go": "package m\n\nimport \"testing\"\n\nfunc TestIt(t *testing.T) {\n" + test + "}\n",
	})
	return &config.Config{Root: repo.Root, Mutation: config.Mutation{Copy: []string{"go.mod", "m.go", "m_test.go"},
		Sample: 1, TimeoutSeconds: 120, Invalid: "build failed",
		Targets: []config.Target{{Path: "m.go", Tests: []string{"go", "test", "."}}}}}
}

const (
	strong = "\tif Less(1, 1) || !Less(1, 2) || Text() != \"ab\" {\n\t\tt.Error()\n\t}\n"
	weak   = "\tif !Less(1, 2) || Text() == \"\" {\n\t\tt.Error()\n\t}\n"
)

func TestHunt(t *testing.T) {
	for _, c := range []struct {
		name, test string
		survivors  int
	}{{"strong", strong, 0}, {"weak", weak, 1}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			settings := project(t, c.test)
			chosen, err := Select(settings, "")
			testkit.Must(t, err)
			report, err := Hunt(settings, chosen)
			testkit.Must(t, err)
			testkit.Same(t, "does not compile", report.Invalid, 1) // "a" - "b"
			testkit.Same(t, "survivors", len(report.Survivors), c.survivors)
			testkit.Same(t, "killed", report.Killed, len(chosen)-1-c.survivors)
			if c.survivors > 0 {
				testkit.Same(t, "which", report.Survivors[0].What, "< to <=")
			}
			left, err := os.ReadFile(filepath.Join(settings.Root, "m.go"))
			testkit.Must(t, err)
			testkit.Same(t, "the project itself", string(left), code)
		})
	}
}

func TestHuntNeedsTestsThatPass(t *testing.T) {
	t.Parallel()
	settings := project(t, "\tt.Error()\n")
	chosen, err := Select(settings, "")
	testkit.Must(t, err)
	if _, err := Hunt(settings, chosen); err == nil {
		t.Error("hunted with tests that fail anyway")
	}
}

func TestSelectTakesTheChangeAndASampleTheCommitFixes(t *testing.T) {
	settings := project(t, strong)
	repo := settings.Root
	before, err := Select(settings, "HEAD")
	testkit.Must(t, err)
	testkit.Same(t, "nothing changed, so a sample", len(before), 1)
	again, err := Select(settings, "HEAD")
	testkit.Must(t, err)
	testkit.Same(t, "the same sample", again, before)
	testkit.Must(t, os.WriteFile(filepath.Join(repo, "m.go"), []byte(code+"\nfunc More(a int) int {\n\treturn a * 3\n}\n"), 0o644))
	after, err := Select(settings, "HEAD")
	testkit.Must(t, err)
	testkit.Same(t, "the change and a sample", len(after), 4)
	for _, p := range after[:3] {
		testkit.Same(t, p.Mutant.What, p.Mutant.Line, 12)
	}
}
