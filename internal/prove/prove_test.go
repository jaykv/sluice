package prove

import (
	"fmt"
	"math/big"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/testkit"
)

func program(t *testing.T, source string) *Program {
	t.Helper()
	p := NewProgram()
	testkit.Must(t, p.Add("x.go", "package x\n"+source))
	return p
}

const clamp = `
func Clamp(value, top int) int {
	if value < 0 {
		return 0
	}
	return min(value, top)
}`

func TestProvesWhatIsTrueAndShowsWhatIsNot(t *testing.T) {
	for _, c := range []struct {
		what, source string
		given        []string
		show, says   string // says "" means proved
	}{
		{"true", clamp, []string{"top >= 0"}, "Clamp(value, top) <= top", ""},
		{"false", clamp, nil, "Clamp(value, top) <= top", "false when top = -1, value = -1"},
		{"assumptions that never hold", clamp, []string{"top > 0", "top < 0"}, "top == 5", "never hold"},
		{"division rounds towards 0", "func Half(n int) int { return n / 2 }", []string{"value > -100"},
			"Half(value) == -Half(-value)", ""},
		{"and not down", "func Half(n int) int { return n / 2 }", nil, "2*Half(value) <= value", "value = -1"},
		{"remainder", "func Odd(n int) bool { return n%2 != 0 }", []string{"value >= 0"},
			"implies(Odd(value), !Odd(value-1))", ""},
		{"no int64 can hold it", "func Next(n int) int { return n + 1 }", nil, "Next(value) > value", "n + 1 can overflow"},
		{"unless it cannot get there", "func Next(n int) int { if n > 100 { return n }; return n + 1 }", nil, "Next(value) >= value", ""},
		{"short circuit guards the right side", "func F(n int) bool { return n < 100 && n+1 < 100 }", nil,
			"implies(F(value), value < 99)", ""},
		{"negating the least int", "func Neg(n int) int { return -n }", nil, "Neg(value) == -value", "can overflow"},
		{"a claim passes too much", "func Same(n int) int { return n }", nil, "Same(value+1) == value+1", "can overflow"},
		{"else and assignment", "func Sign(n int) int { s := 0; if n > 0 { s = 1 } else if n < 0 { s = -1 }; return s }", nil,
			"(Sign(value) == 1) == (value > 0) && Sign(value) >= -1", ""},
	} {
		file := File{Vars: []string{"value", "top"}, Given: c.given}
		got, err := program(t, c.source).Refute(file, Claim{Show: c.show})
		testkit.Must(t, err)
		if (c.says == "") != (got == "") || !strings.Contains(got, c.says) {
			t.Errorf("%s: got %q, want %q", c.what, got, c.says)
		}
	}
}

func TestRefusesWhatItCannotModel(t *testing.T) {
	for _, source := range []string{
		"func F(n int) int { for n > 0 { n = n - 1 }; return n }",
		"func F(n int) int { return n * n }",
		"func F(n int) int { return 10 / n }",
		"func F(n uint) uint { return n }",
		"func F(n float64) int { return 1 }",
		"func F(n int) int { return G(n) }",
		"func F(n int) int { return F(n) }",
		"func F(n int) int { if n > 0 { return 1 } }",
		"func F(n int) int { n += 1; return n }",
		"func F(a, b int) int { return a }",
		"func F(n int) int { return m }",
	} {
		if got, err := program(t, source).Refute(File{Vars: []string{"n"}}, Claim{Show: "F(n) == 0"}); err == nil {
			t.Errorf("%s: gave %q", source, got)
		}
	}
	if _, err := program(t, clamp).Refute(File{}, Claim{Show: "Clamp(1, 2)"}); err == nil {
		t.Error("took a number for a claim")
	}
}

func TestExamples(t *testing.T) {
	p := program(t, clamp+"\nfunc Mod(a, b int) int { return a % b }\nfunc Big(n int) int { return n * 4 }")
	for text, want := range map[string]bool{
		"Clamp(5, 3) == 3": true, "Clamp(-5, 3) == 3": false, "Mod(-7, 3) == -1": true, "-7/2 == -3": true,
		"!(Clamp(1, 1) > 1) && true": true,
	} {
		got, err := p.Holds(text)
		testkit.Must(t, err)
		testkit.Same(t, text, got, want)
	}
	for _, text := range []string{"Clamp(5, 3)", "Nope(1) == 1", "x == 1", "1 +", "Big(9000000000000000000) > 0"} {
		if _, err := p.Holds(text); err == nil {
			t.Errorf("%s: no complaint", text)
		}
	}
}

// The solver against counting: small systems in a small box, where every point can be tried.
func TestTheSolverIsNeverWrong(t *testing.T) {
	dice := rand.New(rand.NewPCG(1, 1))
	names := []string{"a", "b", "c"}
	const edge = 4
	count := map[answer]int{}
	for range 4000 {
		var system []linear
		for _, name := range names {
			system = append(system, variable(name).minus(number(edge)), number(-edge).minus(variable(name)))
		}
		var rows [][4]int64
		for range 1 + dice.IntN(5) {
			row := [4]int64{int64(dice.IntN(25) - 12)}
			l := number(row[0])
			for i, name := range names {
				row[i+1] = int64(dice.IntN(11) - 5)
				l = l.plus(variable(name).scale(big.NewInt(row[i+1])))
			}
			system, rows = append(system, l), append(rows, row)
		}
		exists := false
		for a := int64(-edge); a <= edge; a++ {
			for b := int64(-edge); b <= edge; b++ {
				for c := int64(-edge); c <= edge; c++ {
					ok := true
					for _, row := range rows {
						ok = ok && row[0]+row[1]*a+row[2]*b+row[3]*c <= 0
					}
					exists = exists || ok
				}
			}
		}
		got, at := solve(system)
		count[got]++
		if got == impossible && exists || got == possible && !exists {
			t.Fatalf("said %d with %v, but a solution exists: %t\n%v", got, at, exists, system)
		}
	}
	if count[impossible] < 500 || count[possible] < 500 || count[undecided] > 200 {
		t.Errorf("a poor mix of cases: %v", count)
	}
}

func TestOurClaims(t *testing.T) {
	proved, failed, err := Run(testkit.Root(), testkit.Config(t).Prove.Files, func(string) {})
	testkit.Must(t, err)
	if proved < 9 || failed > 0 {
		t.Errorf("proved %d, failed %d", proved, failed)
	}
	if _, _, err := Run(testkit.Root(), []string{"nowhere/*.toml"}, nil); err == nil {
		t.Error("nothing to prove, and no complaint")
	}
}

// Break the shipped code and some claim must fall.
func TestOurClaimsNoticeBugs(t *testing.T) {
	root := t.TempDir()
	const path = "sample/limiter/core.go"
	source, err := os.ReadFile(filepath.Join(testkit.Root(), path))
	testkit.Must(t, err)
	claims, err := os.ReadFile(filepath.Join(testkit.Root(), "proofs", "limiter.toml"))
	testkit.Must(t, err)
	testkit.Must(t, os.MkdirAll(filepath.Join(root, "sample", "limiter"), 0o755))
	testkit.Must(t, os.WriteFile(filepath.Join(root, "claims.toml"), claims, 0o644))
	for i, bug := range [][2]string{{"max(tat, now)", "min(tat, now)"}, {"> limit", ">= limit"},
		{"return false, tat", "return false, after"}, {"max(0, tat", "max(1, tat"}, {"-limit-now", "-limit"}} {
		broken := strings.Replace(string(source), bug[0], bug[1], 1)
		if broken == string(source) {
			t.Fatalf("%q is not in %s", bug[0], path)
		}
		testkit.Must(t, os.WriteFile(filepath.Join(root, path), []byte(broken), 0o644))
		_, failed, err := Run(root, []string{"claims.toml"}, func(string) {})
		testkit.Must(t, err)
		if failed == 0 {
			t.Error(fmt.Sprintf("bug %d, %q: every claim still holds", i, bug[1]))
		}
	}
}
