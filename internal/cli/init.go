package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// placed is something this program carries, and where it goes in a project.
type placed struct{ from, to string }

// laid is what every project gets.
var laid = []placed{
	{"template/sluice.toml", "sluice.toml"},
	{"template/AGENTS.md", "AGENTS.md"},
	{".agents/skills", ".agents/skills"},
	{"evals", "evals"},
	{"projects", "projects"},
	{"template/tasks", "tasks"},
}

func runInit(c *call) (int, error) {
	actions := c.Bool("github-actions", false, "also write the workflows for a gate on GitHub Actions")
	preset := c.String("preset", "claude", "agent preset for sluice.toml: claude, mixed, or grok")
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	if _, err := presetAgents(*preset); err != nil {
		return 0, err
	}
	items := laid
	if *actions {
		items = append(slices.Clone(laid), placed{"template/workflows", ".github/workflows"})
	}
	wrote, kept := 0, 0
	for _, item := range items {
		err := fs.WalkDir(c.app.Assets, item.from, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			to := filepath.FromSlash(path.Join(item.to, strings.TrimPrefix(name, item.from)))
			text, err := fs.ReadFile(c.app.Assets, name)
			if err != nil {
				return err
			}
			if item.from == "template/sluice.toml" && *preset != "claude" {
				replaced, err := applyPreset(string(text), *preset)
				if err != nil {
					return err
				}
				text = []byte(replaced)
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			text = []byte(strings.ReplaceAll(string(text), "SLUICE_VERSION_HERE", c.app.Version))
			file, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if errors.Is(err, fs.ErrExist) {
				fmt.Println("kept  " + filepath.ToSlash(to) + ", which was there already")
				kept++
				return nil
			}
			if err != nil {
				return err
			}
			defer file.Close()
			wrote++
			_, err = file.Write(text)
			return err
		})
		if err != nil {
			return 0, err
		}
	}
	fmt.Printf("wrote %d files, kept %d. Next: put your own checks in sluice.toml, then `sluice check`\n", wrote, kept)
	return exitOK, nil
}

func presetAgents(name string) (string, error) {
	switch name {
	case "", "claude":
		return "", nil
	case "mixed":
		return `[agents.builder_a]
model = "opus"
cmd = ["claude", "-p", "--model", "{model}", "--permission-mode", "acceptEdits", "--allowedTools", "Bash"]

[agents.builder_b]
model = "grok-build"
cmd = ["grok", "--headless", "--model", "{model}"]

[agents.reviewer_1]
model = "gpt-5.4"
cmd = ["codex", "exec", "--model", "{model}", "-"]

[agents.reviewer_2]
model = "gemini-2.5-pro"
cmd = ["gemini", "-p", "--model", "{model}"]

# For skill evals: who takes the test, and who compares answers that code cannot grade.
[agents.subject]
model = "sonnet"
cmd = ["claude", "-p", "--model", "{model}", "--tools", ""]

[agents.judge]
model = "opus"
cmd = ["claude", "-p", "--model", "{model}", "--tools", ""]`, nil
	case "grok":
		return `[agents.builder_a]
model = "grok-4-heavy"
cmd = ["grok", "--headless", "--model", "{model}"]

[agents.builder_b]
model = "grok-build"
cmd = ["grok", "--headless", "--model", "{model}"]

[agents.reviewer_1]
model = "grok-4"
cmd = ["grok", "--headless", "--model", "{model}"]

[agents.reviewer_2]
model = "grok-4-fast"
cmd = ["grok", "--headless", "--model", "{model}"]

# For skill evals: who takes the test, and who compares answers that code cannot grade.
[agents.subject]
model = "grok-4-fast"
cmd = ["grok", "--headless", "--model", "{model}"]

[agents.judge]
model = "grok-4-heavy"
cmd = ["grok", "--headless", "--model", "{model}"]`, nil
	default:
		return "", fmt.Errorf("unknown preset %q: choose claude, mixed, or grok", name)
	}
}

func applyPreset(text, name string) (string, error) {
	block, err := presetAgents(name)
	if err != nil || block == "" {
		return text, err
	}
	start := strings.Index(text, "[agents.builder_a]")
	end := strings.Index(text, "\n# Three projects.")
	if start < 0 || end < start {
		return "", fmt.Errorf("template sluice.toml is missing agents section")
	}
	return text[:start] + block + "\n" + text[end:], nil
}
