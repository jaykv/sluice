// Package cli is the command line. `sluice help` lists everything.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jaykv/sluice/internal/attest"
	"github.com/jaykv/sluice/internal/audit"
	"github.com/jaykv/sluice/internal/bench"
	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/demo"
	"github.com/jaykv/sluice/internal/flow"
	"github.com/jaykv/sluice/internal/gate"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/inbox"
	"github.com/jaykv/sluice/internal/mutate"
	"github.com/jaykv/sluice/internal/prove"
	"github.com/jaykv/sluice/internal/queue"
	"github.com/jaykv/sluice/internal/remote"
	"github.com/jaykv/sluice/internal/serve"
	"github.com/jaykv/sluice/internal/skill"
)

// App is what the command line needs from outside.
type App struct {
	Version string
	Assets  fs.FS // the files `sluice init` lays down
}

// Exit codes: 0 is good, 1 is a check that failed, 2 is a command that could not do its work.
const (
	exitOK      = 0
	exitFailed  = 1
	exitBroken  = 2
	exitHandOff = 3 // a task that two rounds did not settle
)

func commands() []command {
	return []command{
		{name: "demo", text: "Run the whole factory in seconds, with scripted agents and no network", run: runDemo},
		{name: "init", args: "[flags]", text: "Set this repository up: settings, skills and charters", run: runInit},
		{name: "serve", args: "[flags]", text: "Start the local HTTP/SSE API for sluice-ui (--demo for sample data)", run: runServe},
		{name: "inbox", args: "[flags]", text: "List pending human decisions and raw ideas", run: runInbox},
		{name: "check", args: "[flags] [check...]", text: "Run the gate's checks on this checkout, or only the ones named", run: runCheck},
		{name: "run", args: "[flags] tasks/<id>.toml", text: "Take one task through blinded build and review", run: runTask},
		{name: "queue", args: "[flags]", text: "Land what is waiting", run: runQueue},
		{name: "tasks", args: "[flags]", text: "List open tasks, most urgent first, with where each one stands", run: runTasks},
		{name: "charter", args: "<project>", text: "Print a project's standing brief", run: runCharter},
		{name: "eval skill", args: "[flags] <skill>", text: "Blinded A/B of an edited skill", run: evalSkill},
		{name: "eval ablate", args: "[flags] <skill>", text: "Find rules with no lift", run: evalAblate},
		{name: "eval untested", args: "<skill>", text: "Let a new skill in without evidence. The audit keeps listing it", run: evalUntested},
		{name: "decision", args: "[flags] <id>", text: "Keep a decision you made as an eval case", run: runDecision},
		{name: "autonomy", args: "[flags]", text: "Say which decisions agents have earned", run: runAutonomy},
		{name: "audit", args: "[flags]", text: "Report what the gate cannot see one commit at a time", run: runAudit},
		{name: "keygen", text: "Make a signing key", run: runKeygen},
		{name: "prove", args: "[file...]", text: "Prove the claims in proofs/ about Go functions", run: runProve},
		{name: "mutate", args: "[flags]", text: "Plant bugs in Go code and see whether the tests notice", run: runMutate},
		{name: "bench", args: "[flags]", text: "Interleaved benchmarks against the base", run: runBench},
		{name: "go-counters", args: "<package> <Test>", text: "Count the work of one Go test, as a benchmark", run: runGoCounters},
		{name: "lint-skills", args: "[flags]", text: "Check skill files and their eval receipts", run: runLint},
		{name: "examples", args: "<file.go> <examples>", text: "Check examples of pure Go functions, with no compiler", run: runExamples},
		{name: "version", text: "Print the version", run: func(c *call) (int, error) {
			fmt.Println(c.app.Version)
			return exitOK, c.parse(0, 0)
		}},
		{name: "demo-agent", args: "<model>", text: "Play an agent in the demo", hidden: true, run: runDemoAgent},
	}
}

// Main runs one command and gives its exit code.
func Main(app App, args []string) int {
	all := commands()
	if len(args) == 0 || slices.Contains([]string{"help", "-h", "-help", "--help"}, args[0]) {
		fmt.Print("A software factory for coding agents.\n\nUsage: sluice <command>\n\n")
		for _, c := range all {
			if !c.hidden {
				fmt.Printf("  %-14s %s\n", c.name, c.text)
			}
		}
		fmt.Print("\n`sluice <command> -h` tells more.\n")
		return exitOK
	}
	if args[0] == "--version" {
		args[0] = "version"
	}
	c, rest, ok := find(all, args)
	if !ok {
		fmt.Fprintf(os.Stderr, "sluice: no command %q. `sluice help` lists them\n", args[0])
		return exitBroken
	}
	code, err := c.run(newCall(&app, c, rest))
	if errors.Is(err, errUsage) {
		return exitBroken
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sluice:", err)
		return exitBroken
	}
	return code
}

func here() (*config.Config, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return config.Find(dir)
}

func say(text string) { fmt.Println(text) }

func verdict(bad bool) int {
	if bad {
		return exitFailed
	}
	return exitOK
}

func runDemo(c *call) (int, error) {
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	_, err := demo.Play(func(format string, args ...any) { fmt.Printf(format+"\n", args...) })
	return exitOK, err
}

func runDemoAgent(c *call) (int, error) {
	if err := c.parse(1, 1); err != nil {
		return 0, err
	}
	prompt, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 0, err
	}
	return exitOK, demo.Agent(c.words[0], string(prompt))
}

func runServe(c *call) (int, error) {
	addr := c.String("addr", "127.0.0.1:7420", "address to listen on")
	demoMode := c.Bool("demo", false, "serve realistic sample factory data with no repository needed")
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	var settings *config.Config
	if !*demoMode {
		var err error
		if settings, err = here(); err != nil {
			return 0, err
		}
	}
	srv := serve.New(settings, *demoMode)
	fmt.Printf("sluice API listening on http://%s (demo=%v)\n", *addr, *demoMode)
	return exitOK, http.ListenAndServe(*addr, srv.Handler())
}

func runInbox(c *call) (int, error) {
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	decisions, err := inbox.LoadDecisions(settings.Root)
	if err != nil {
		return 0, err
	}
	ideas, err := inbox.LoadIdeas(settings.Root)
	if err != nil {
		return 0, err
	}
	fmt.Printf("Decisions waiting on you: %d\n", len(decisions))
	for _, d := range decisions {
		fmt.Printf("  %s  [%s/%s]  %s — %s\n", d.ID, d.Skill, d.Area, d.Title, d.Summary)
	}
	fmt.Printf("Ideas in intake: %d\n", len(ideas))
	for _, idea := range ideas {
		fmt.Printf("  %s  [%s · %s]  %s\n", idea.ID, idea.Project, idea.Stage, idea.Title)
	}
	return exitOK, nil
}

// based adds --base and gives a function that settles it once flags are parsed.
func based(c *call) func(*config.Config) (string, error) {
	base := c.String("base", "", "commit to compare with (default: where this left main)")
	return func(settings *config.Config) (string, error) {
		repo := git.Repo{Root: settings.Root}
		if *base != "" {
			return repo.Run("rev-parse", "--verify", *base+"^{commit}")
		}
		return gate.MergeBase(repo, settings.Queue)
	}
}

func runCheck(c *call) (int, error) {
	base := based(c)
	sha := c.String("sha", "", "fail unless HEAD is exactly this commit and nothing is edited")
	allowWeaken := c.Bool("allow-weaken", false, "allow removing checks or lowering min_work compared to base")
	if err := c.parse(0, -1); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	repo := git.Repo{Root: settings.Root}
	if *sha != "" {
		if err := gate.Exact(repo, *sha); err != nil {
			return 0, err
		}
	}
	from, err := base(settings)
	if err != nil {
		return 0, err
	}
	if !*allowWeaken {
		if err := gate.VerifyPinned(repo, from, settings); err != nil {
			fmt.Println("FAIL gate-pin:", err)
			return exitFailed, nil
		}
	}
	head, err := repo.Head()
	if err != nil {
		return 0, err
	}
	fmt.Printf("gating %s against %s\n", head, from)
	bad := false
	err = gate.Run(settings, settings.Root, from, c.words, func(o gate.Outcome) {
		word := "PASS"
		if !o.OK {
			word, bad = "FAIL", true
		}
		fmt.Printf("%s %s: %s, work %d\n", word, o.Name, o.Note, o.Work)
		if !o.OK {
			fmt.Println(o.Out)
		}
	})
	return verdict(bad), err
}

func runMutate(c *call) (int, error) {
	base := based(c)
	all := c.Bool("all", false, "the whole scope, not only this change")
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	from := ""
	if !*all {
		if from, err = base(settings); err != nil {
			return 0, err
		}
	}
	planted, err := mutate.Select(settings, from)
	if err != nil {
		return 0, err
	}
	report, err := mutate.Hunt(settings, planted)
	if err != nil {
		return 0, err
	}
	for _, m := range report.Survivors {
		fmt.Printf("SURVIVED %s:%d %s\n", m.Path, m.Line, m.What)
	}
	fmt.Printf("killed %d planted bugs, %d survived, %d did not compile\n",
		report.Killed, len(report.Survivors), report.Invalid)
	return verdict(len(report.Survivors) > 0), nil
}

func runProve(c *call) (int, error) {
	if err := c.parse(0, -1); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	files := c.words
	if len(files) == 0 {
		files = settings.Prove.Files
	}
	proved, failed, err := prove.Run(settings.Root, files, say)
	if err != nil {
		return 0, err
	}
	fmt.Printf("proved %d claims\n", proved)
	return verdict(failed > 0), nil
}

func runExamples(c *call) (int, error) {
	if err := c.parse(2, 2); err != nil {
		return 0, err
	}
	program := prove.NewProgram()
	source, err := os.ReadFile(c.words[0])
	if err != nil {
		return 0, err
	}
	if err := program.Add(c.words[0], string(source)); err != nil {
		return 0, err
	}
	text, err := os.ReadFile(c.words[1])
	if err != nil {
		return 0, err
	}
	checked, bad := 0, false
	for line := range strings.Lines(string(text)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		holds, err := program.Holds(line)
		if err != nil {
			return 0, err
		}
		checked++
		if !holds {
			bad = true
			fmt.Println("FALSE " + line)
		}
	}
	fmt.Printf("checked %d examples\n", checked)
	return verdict(bad), nil
}

func runBench(c *call) (int, error) {
	base := based(c)
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	from, err := base(settings)
	if err != nil {
		return 0, err
	}
	report, err := bench.Compare(settings, from)
	if err != nil {
		return 0, err
	}
	for _, line := range report.Lines {
		fmt.Println(line)
	}
	for _, problem := range report.Problems {
		fmt.Println("REGRESSED " + problem)
	}
	fmt.Printf("finished %d benchmark runs\n", report.Runs)
	return verdict(len(report.Problems) > 0), nil
}

func runGoCounters(c *call) (int, error) {
	if err := c.parse(2, 2); err != nil {
		return 0, err
	}
	counters, err := bench.GoCounters(".", c.words[0], c.words[1])
	if err != nil {
		return 0, err
	}
	text, err := json.Marshal(counters)
	fmt.Println(string(text))
	return exitOK, err
}

func seedOr(random bool, given uint64) uint64 {
	if random {
		return rand.Uint64()
	}
	return given
}

func runTask(c *call) (int, error) {
	seed := c.Uint64("seed", 0, "fix the order reviewers see things in (default: random)")
	if err := c.parse(1, 1); err != nil {
		return 0, err
	}
	secret, err := attest.Key()
	if err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	task, err := flow.LoadTask(c.words[0])
	if err != nil {
		return 0, err
	}
	base, err := remote.New(settings, secret).Main()
	if err != nil {
		return 0, err
	}
	factory, err := flow.New(settings, secret, seedOr(*seed == 0, *seed))
	if err != nil {
		return 0, err
	}
	outcome, err := factory.Run(task, base)
	if err != nil {
		return 0, err
	}
	name := fmt.Sprintf("%s-%s-%d.json", task.ID, base[:8], outcome.Seed)
	path := filepath.Join(settings.Root, ".sluice", "runs", name)
	text, err := json.MarshalIndent(outcome, "", "  ")
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	if err := os.WriteFile(path, append(text, '\n'), 0o644); err != nil {
		return 0, err
	}
	fmt.Println(strings.TrimSpace(fmt.Sprintf("%s after %d round(s) %s", outcome.Status, len(outcome.Rounds), outcome.Reason)))
	fmt.Println("record: .sluice/runs/" + name)
	if outcome.Status != flow.Submitted {
		return exitHandOff, nil
	}
	return exitOK, nil
}

// repository is the owner/name that a remote's address ends in.
var repositoryName = regexp.MustCompile(`([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)

func repository(settings *config.Config) (string, error) {
	if named := os.Getenv("GITHUB_REPOSITORY"); named != "" {
		return named, nil
	}
	url, err := git.Repo{Root: settings.Root}.Run("remote", "get-url", settings.Queue.Remote)
	if err != nil {
		return "", err
	}
	found := repositoryName.FindStringSubmatch(url)
	if found == nil {
		return "", fmt.Errorf("cannot read owner/name from %s", url)
	}
	return found[1], nil
}

func runQueue(c *call) (int, error) {
	kind := c.String("gate", "local", "local, or github to run the checks on GitHub Actions")
	watch := c.Duration("watch", 0, "keep going, looking this often, like 30s")
	weak := c.Bool("no-workflows", false, "bounce changes to workflows, for a token that cannot push them")
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	secret, err := attest.Key()
	if err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	var judge queue.Gate
	switch *kind {
	case "local":
		judge = gate.Local{Config: settings, Say: say}
	case "github":
		name, err := repository(settings)
		if err != nil {
			return 0, err
		}
		api, err := gate.GitHubAPI()
		if err != nil {
			return 0, err
		}
		judge = gate.GitHub{Config: settings, Repository: name, API: api, Poll: 10 * time.Second, Say: say}
	default:
		return 0, fmt.Errorf("--gate is local or github, not %q", *kind)
	}
	origin := remote.New(settings, secret)
	origin.WeakToken = *weak
	line := queue.New(origin, judge, settings.Queue.Core, settings.Queue.MaxBatch, settings.Queue.GateRetries)
	line.FlakeRetries = settings.Queue.FlakeRetries
	line.Now = func() string { return time.Now().UTC().Format(time.RFC3339) }
	if _, err := origin.Main(); err != nil {
		return 0, err
	}
	past, err := origin.Ledger()
	if err != nil {
		return 0, err
	}
	seen := len(past)
	for {
		_, stopped := line.Drain(1000)
		events, err := origin.Ledger()
		if err != nil {
			return 0, err
		}
		for _, event := range events[seen:] {
			text, err := json.Marshal(event)
			if err != nil {
				return 0, err
			}
			fmt.Println(string(text))
		}
		seen = len(events)
		if stopped != nil {
			return 0, fmt.Errorf("the queue stopped: %w", stopped)
		}
		if *watch == 0 {
			main, err := origin.Main()
			fmt.Printf("queue empty after %d gate runs, main at %s\n", line.GateRuns, main)
			return exitOK, err
		}
		time.Sleep(*watch)
	}
}

func runTasks(c *call) (int, error) {
	project := c.String("project", "", "only this project's")
	all := c.Bool("all", false, "landed ones too")
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	origin := remote.New(settings, nil)
	waiting, err := origin.Waiting()
	if err != nil {
		return 0, err
	}
	ledger, err := origin.Ledger()
	if err != nil {
		return 0, err
	}
	state := map[string]string{}
	reason := map[string]string{}
	for _, event := range ledger {
		if event.Event == "landed" || event.Event == "bounced" {
			state[event.ID] = event.Event
			reason[event.ID] = event.Reason
		}
	}
	for _, s := range waiting {
		state[s.ID] = "waiting to land"
		reason[s.ID] = ""
	}
	paths, err := filepath.Glob(filepath.Join(settings.Root, "tasks", "*.toml"))
	if err != nil {
		return 0, err
	}
	var tasks []flow.Task
	for _, path := range paths {
		task, err := flow.LoadTask(path)
		if err != nil {
			return 0, err
		}
		tasks = append(tasks, task)
	}
	slices.SortStableFunc(tasks, func(a, b flow.Task) int { return a.Priority - b.Priority })
	for _, task := range tasks {
		stands := state[task.ID]
		if stands == "" {
			stands = "open"
		}
		shown := stands
		if stands == "bounced" && reason[task.ID] != "" {
			shown = fmt.Sprintf("bounced (%s)", reason[task.ID])
		}
		if (*project == "" || *project == task.Project) && (*all || stands != "landed") {
			fmt.Printf("%d  %s  [%s]  %s  %s\n", task.Priority, task.ID, task.Project, shown, task.Title)
		}
	}
	return exitOK, nil
}

func runCharter(c *call) (int, error) {
	if err := c.parse(1, 1); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	project, known := settings.Projects[c.words[0]]
	if !known {
		return 0, fmt.Errorf("no project %q in sluice.toml", c.words[0])
	}
	text, err := os.ReadFile(filepath.Join(settings.Root, project.Charter))
	fmt.Print(string(text))
	return exitOK, err
}

func runKeygen(c *call) (int, error) {
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	fmt.Println(attest.NewKey())
	return exitOK, nil
}

func runAudit(c *call) (int, error) {
	quick := c.Bool("quick", false, "only look for pushes around the queue")
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	origin := remote.New(settings, nil)
	main, err := origin.Main()
	if err != nil {
		return 0, err
	}
	ledger, err := origin.Ledger()
	if err != nil {
		return 0, err
	}
	strays, err := audit.History(origin.Git, main, ledger)
	if err != nil {
		return 0, err
	}
	if *quick {
		for _, stray := range strays {
			fmt.Println(stray)
		}
		if len(ledger) == 0 {
			fmt.Println("the queue has landed nothing yet")
		} else if len(strays) == 0 {
			fmt.Printf("every commit up to %s came through the queue\n", main[:12])
		}
		return verdict(len(strays) > 0), nil
	}
	planted, err := mutate.Select(settings, "")
	if err != nil {
		return 0, err
	}
	report, err := mutate.Hunt(settings, planted)
	if err != nil {
		return 0, err
	}
	var weak []string
	for _, m := range report.Survivors {
		weak = append(weak, fmt.Sprintf("%s:%d %s", m.Path, m.Line, m.What))
	}
	debt, err := audit.SkillDebt(settings.Root)
	if err != nil {
		return 0, err
	}
	excused, err := audit.Excused(settings)
	if err != nil {
		return 0, err
	}
	stats, err := audit.FactoryStats(settings.Root, ledger)
	if err != nil {
		return 0, err
	}
	landed, bounced := 0, 0
	for _, event := range ledger {
		switch event.Event {
		case "landed":
			landed++
		case "bounced":
			bounced++
		}
	}
	fmt.Printf("# Audit of %s\n\nLedger: %d landed, %d bounced\n", main[:12], landed, bounced)
	for _, section := range []struct {
		title string
		items []string
	}{
		{"Around the queue", strays},
		{"Factory metrics (G7 / G8)", stats},
		{fmt.Sprintf("Planted bugs that survived (killed %d)", report.Killed), weak},
		{"Skills to prove or cut", debt},
		{"Lines excused from mutation", excused},
	} {
		fmt.Printf("\n## %s\n\n", section.title)
		for _, item := range section.items {
			fmt.Println("- " + item)
		}
		if len(section.items) == 0 {
			fmt.Println("Nothing.")
		}
	}
	return verdict(len(strays)+len(weak) > 0), nil
}

func skillAt(repo git.Repo, commit, name string) *skill.Skill {
	code, text, _ := repo.Raw("", "show", commit+":"+skill.Folder+"/"+name+"/SKILL.md")
	if code != 0 {
		return nil
	}
	return &skill.Skill{Name: name, Text: strings.ReplaceAll(text, "\r\n", "\n")}
}
