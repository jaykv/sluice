// Package mutate plants bugs. The tests must kill every one of them, or the commit blocks.
//
// Each gate run mutates every line the change touched, plus a sample of the rest of the scope
// picked by the commit's own SHA, so the check always has work and drift is found over time. The
// audit mutates everything.
//
// A mutant that cannot change behaviour is marked on its line with `// equivalent: why`.
package mutate

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"hash/fnv"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/proc"
)

var swaps = map[token.Token]token.Token{
	token.LSS: token.LEQ, token.LEQ: token.LSS, token.GTR: token.GEQ, token.GEQ: token.GTR,
	token.EQL: token.NEQ, token.NEQ: token.EQL,
	token.ADD: token.SUB, token.SUB: token.ADD, token.MUL: token.ADD, token.QUO: token.MUL,
	token.REM: token.MUL, token.LAND: token.LOR, token.LOR: token.LAND,
	token.ADD_ASSIGN: token.SUB_ASSIGN, token.SUB_ASSIGN: token.ADD_ASSIGN,
	token.INC: token.DEC, token.DEC: token.INC,
}

var excuse = regexp.MustCompile(`//\s*equivalent:\s*(\S.*)`)

// Mutant is one planted bug: a stretch of the file replaced.
type Mutant struct {
	Path string
	Line int
	What string
	from int
	to   int
	new  string
}

func (m Mutant) Apply(source string) string { return source[:m.from] + m.new + source[m.to:] }

// Excused lists lines marked as having only equivalent mutants, as line numbers with the reason.
func Excused(source string) map[int]string {
	found := map[int]string{}
	for i, line := range strings.Split(source, "\n") {
		if why := excuse.FindStringSubmatch(line); why != nil {
			found[i+1] = strings.TrimSpace(why[1])
		}
	}
	return found
}

// Mutants plants every single-fault bug in a Go file, or only those touching the given lines.
func Mutants(path, source string, lines map[int]bool) ([]Mutant, error) {
	files := token.NewFileSet()
	tree, err := parser.ParseFile(files, path, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	excused := Excused(source)
	var found []Mutant
	at := func(pos token.Pos) token.Position { return files.Position(pos) }
	plant := func(node ast.Node, from, to token.Pos, what, new string) {
		first, last := at(node.Pos()).Line, at(node.End()).Line
		line := at(from).Line
		if excused[line] != "" {
			return
		}
		if lines != nil {
			touched := false
			for n := first; n <= last; n++ {
				touched = touched || lines[n]
			}
			if !touched {
				return
			}
		}
		found = append(found, Mutant{path, line, what, at(from).Offset, at(to).Offset, new})
	}
	swap := func(node ast.Node, pos token.Pos, op token.Token) {
		if other, ok := swaps[op]; ok {
			plant(node, pos, pos+token.Pos(len(op.String())), op.String()+" to "+other.String(), other.String())
		}
	}
	text := func(node ast.Node) string { return source[at(node.Pos()).Offset:at(node.End()).Offset] }

	var results []*ast.FieldList // of the functions we are inside
	var visit func(ast.Node) bool
	inside := func(kind *ast.FuncType, body *ast.BlockStmt) {
		if body != nil {
			results = append(results, kind.Results)
			ast.Inspect(body, visit)
			results = results[:len(results)-1]
		}
	}
	visit = func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncDecl:
			inside(n.Type, n.Body)
			return false
		case *ast.FuncLit:
			inside(n.Type, n.Body)
			return false
		case *ast.ImportSpec, *ast.StructType, *ast.InterfaceType:
			return false
		case *ast.BinaryExpr:
			swap(n, n.OpPos, n.Op)
		case *ast.AssignStmt:
			swap(n, n.TokPos, n.Tok)
		case *ast.IncDecStmt:
			swap(n, n.TokPos, n.Tok)
		case *ast.UnaryExpr:
			if n.Op == token.NOT {
				plant(n, n.OpPos, n.X.Pos(), "dropped !", "")
			}
		case *ast.BasicLit:
			if value, err := strconv.Atoi(n.Value); err == nil && n.Kind == token.INT {
				plant(n, n.Pos(), n.End(), fmt.Sprintf("%d to %d", value, value+1), strconv.Itoa(value+1))
			}
		case *ast.Ident:
			if n.Name == "true" || n.Name == "false" {
				other := strconv.FormatBool(n.Name != "true")
				plant(n, n.Pos(), n.End(), n.Name+" to "+other, other)
			}
		case *ast.CallExpr:
			if name, ok := n.Fun.(*ast.Ident); ok && (name.Name == "min" || name.Name == "max") {
				other := map[string]string{"min": "max", "max": "min"}[name.Name]
				plant(name, name.Pos(), name.End(), name.Name+" to "+other, other)
			}
		case *ast.ReturnStmt:
			if len(results) > 0 {
				kinds := kindsOf(results[len(results)-1])
				if len(kinds) != len(n.Results) {
					return true
				}
				for i, value := range n.Results {
					if zero := zeroOf(kinds[i]); zero != "" && text(value) != zero {
						plant(n, value.Pos(), value.End(), "returned "+zero, zero)
					}
				}
			}
		}
		return true
	}
	ast.Inspect(tree, visit)
	return found, nil
}

func kindsOf(results *ast.FieldList) []ast.Expr {
	if results == nil {
		return nil
	}
	var kinds []ast.Expr
	for _, field := range results.List {
		for range max(1, len(field.Names)) {
			kinds = append(kinds, field.Type)
		}
	}
	return kinds
}

// zeroOf is the zero value of a type, where its name alone gives it away. true and false are
// mutated anyway, so a bool returned as an expression becomes false.
func zeroOf(kind ast.Expr) string {
	switch k := kind.(type) {
	case *ast.StarExpr, *ast.ArrayType, *ast.MapType, *ast.FuncType, *ast.InterfaceType:
		return "nil"
	case *ast.Ident:
		switch k.Name {
		case "bool":
			return "false"
		case "string":
			return `""`
		case "error", "any":
			return "nil"
		case "int", "int64", "float64", "uint64":
			return "0"
		}
	}
	return ""
}

var hunk = regexp.MustCompile(`(?m)^@@ -\S+ \+(\d+)(?:,(\d+))? @@`)

// ChangedLines are the lines of a file that differ from base.
func ChangedLines(repo git.Repo, base, path string) (map[int]bool, error) {
	diff, err := repo.Run("diff", "--unified=0", "--no-color", base, "--", path)
	if err != nil {
		return nil, err
	}
	lines := map[int]bool{}
	for _, m := range hunk.FindAllStringSubmatch(diff, -1) {
		start, _ := strconv.Atoi(m[1])
		count := 1
		if m[2] != "" {
			count, _ = strconv.Atoi(m[2])
		}
		for n := start; n < start+count; n++ {
			lines[n] = true
		}
	}
	return lines, nil
}

// Planted is a mutant and the tests that should kill it.
type Planted struct {
	Mutant Mutant
	Tests  []string
}

// Select plants everything if base is "", or else the lines changed since base plus a sample of
// the rest that the commit itself fixes.
func Select(config *config.Config, base string) ([]Planted, error) {
	var chosen, rest []Planted
	repo := git.Repo{Root: config.Root}
	for _, target := range config.Mutation.Targets {
		source, err := os.ReadFile(filepath.Join(config.Root, target.Path))
		if err != nil {
			return nil, err
		}
		all, err := Mutants(target.Path, string(source), nil)
		if err != nil {
			return nil, err
		}
		touched := all
		if base != "" {
			lines, err := ChangedLines(repo, base, target.Path)
			if err != nil {
				return nil, err
			}
			if touched, err = Mutants(target.Path, string(source), lines); err != nil {
				return nil, err
			}
		}
		for _, m := range all {
			if slices.Contains(touched, m) {
				chosen = append(chosen, Planted{m, target.Tests})
			} else {
				rest = append(rest, Planted{m, target.Tests})
			}
		}
	}
	if base != "" {
		head, err := repo.Head()
		if err != nil {
			return nil, err
		}
		seed := fnv.New64a()
		seed.Write([]byte(head))
		for _, at := range rand.New(rand.NewPCG(seed.Sum64(), 3)).Perm(len(rest))[:min(config.Mutation.Sample, len(rest))] {
			chosen = append(chosen, rest[at])
		}
	}
	return chosen, nil
}

// Report of a hunt. A bug that does not compile proves nothing about the tests, so it is counted
// apart.
type Report struct {
	Killed    int
	Invalid   int
	Survivors []Mutant
}

func copyInto(root, name, to string) error {
	return filepath.WalkDir(filepath.Join(root, name), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o644)
	})
}

// Hunt runs each mutant's tests against it, in parallel, in private copies of the project.
func Hunt(config *config.Config, planted []Planted) (Report, error) {
	var report Report
	settings := config.Mutation
	invalid, err := regexp.Compile(settings.Invalid)
	if err != nil {
		return report, fmt.Errorf("mutation.invalid: %w", err)
	}
	limit := time.Duration(settings.TimeoutSeconds) * time.Second
	err = git.Scratch(func(space string) error {
		workers := max(1, runtime.NumCPU())
		homes := make(chan string, workers)
		for n := range workers {
			home := filepath.Join(space, strconv.Itoa(n))
			for _, name := range settings.Copy {
				if err := copyInto(config.Root, name, home); err != nil {
					return err
				}
			}
			homes <- home
		}
		patience := map[string]time.Duration{}
		for _, p := range planted {
			name := strings.Join(p.Tests, "\x00")
			if _, done := patience[name]; done {
				continue
			}
			var took time.Duration
			for range 2 { // the first run also fills caches
				started := time.Now()
				if clean := proc.Run(proc.Fill(p.Tests), filepath.Join(space, "0"), nil, limit, ""); clean.Code != 0 {
					return fmt.Errorf("tests fail with no bug planted: %s\n%s", p.Mutant.Path, clean.Out)
				}
				took = time.Since(started)
			}
			// A planted bug may loop forever, so wait ten times as long as the clean run took.
			patience[name] = min(limit, 5*time.Second+10*took)
		}

		var group sync.WaitGroup
		var lock sync.Mutex
		var failed error
		for _, p := range planted {
			home := <-homes
			group.Go(func() {
				defer func() { homes <- home }()
				result, err := try(home, p, patience[strings.Join(p.Tests, "\x00")])
				lock.Lock()
				defer lock.Unlock()
				switch {
				case err != nil:
					failed = err
				case result.Code == 0:
					report.Survivors = append(report.Survivors, p.Mutant)
				case !result.TimedOut && settings.Invalid != "" && invalid.MatchString(result.Out):
					report.Invalid++
				default:
					report.Killed++
				}
			})
		}
		group.Wait()
		return failed
	})
	slices.SortFunc(report.Survivors, func(a, b Mutant) int {
		return strings.Compare(fmt.Sprintf("%s:%06d", a.Path, a.Line), fmt.Sprintf("%s:%06d", b.Path, b.Line))
	})
	return report, err
}

func try(home string, p Planted, limit time.Duration) (proc.Result, error) {
	file := filepath.Join(home, p.Mutant.Path)
	original, err := os.ReadFile(file)
	if err != nil {
		return proc.Result{}, err
	}
	if err := os.WriteFile(file, []byte(p.Mutant.Apply(string(original))), 0o644); err != nil {
		return proc.Result{}, err
	}
	result := proc.Run(proc.Fill(p.Tests), home, nil, limit, "")
	return result, os.WriteFile(file, original, 0o644)
}
