package demo

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jaykv/sluice/internal/flow"
)

const (
	good = `
// Remaining is how many requests would be admitted right now.
func Remaining(tat, now, interval, limit int) int {
	return (limit - Owed(tat, now)) / interval
}
`
	example = `
Remaining(0, 0, 10, 30) == 3
Remaining(10, 0, 10, 30) == 2
`
	// By hand: at tick 50 the bucket has long been full again, so 3 requests may go.
	repro = "Remaining(10, 50, 10, 30) == 3\n"
	wolf  = "Next(0, 0, 10) == 10\n"
)

var bad = strings.Replace(good, "Owed(tat, now)", "(tat - now)", 1)

// Agent stands in for a real agent command: a model's name, and its prompt on stdin.
//
// They make the mistakes worth demonstrating. first builds well. second ships a bug that its own
// examples miss, and fixes it when shown. stubborn ships the same bug and never fixes it. third
// and fourth review by running the code, and third also cries wolf. mute approves without a
// review.
func Agent(model, prompt string) error {
	model, _, _ = strings.Cut(model, "-")
	switch model {
	case "first", "second", "stubborn":
		return build(model, prompt)
	case "mute":
		fmt.Println("LGTM")
		return nil
	}
	return review(model)
}

func edit(path, old, new string) error {
	text, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !strings.Contains(string(text), old) {
		return fmt.Errorf("%q is not in %s", old, path)
	}
	return os.WriteFile(path, []byte(strings.ReplaceAll(string(text), old, new)), 0o644)
}

func add(path, more string) error {
	text, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(text, more...), 0o644)
}

func build(model, prompt string) error {
	switch {
	case strings.Contains(prompt, "It was blocked"):
		if model == "stubborn" {
			return nil
		}
		return edit("limiter.go", bad, good)
	case strings.Contains(prompt, "how many requests are left"):
		body := bad
		if model == "first" {
			body = good
		}
		return errors.Join(add("limiter.go", body), add("examples.txt", example))
	case strings.Contains(prompt, "Rename Owed"):
		return errors.Join(edit("limiter.go", "Owed(", "Debt("), edit("limiter.go", "// Owed", "// Debt"))
	case strings.Contains(prompt, "Say what a tick is"):
		return edit("limiter.go", "// A key's whole", "// A tick is any unit of time you pick. A key's whole")
	}
	return errors.New("this scripted agent knows no such task")
}

func review(model string) error {
	diffs, err := filepath.Glob("*.diff")
	if err != nil {
		return err
	}
	said := flow.Review{Findings: map[string][]flow.Repro{}}
	for _, path := range diffs {
		label := strings.TrimSuffix(path, ".diff")
		if said.Prefer == "" {
			said.Prefer = label
		}
		diff, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		found := []flow.Repro{}
		run := []string{"{sluice}", "examples", "limiter.go", "repro.txt"}
		if strings.Contains(string(diff), "+func Remaining") {
			found = append(found, flow.Repro{Title: "Remaining promises more than is admitted",
				Files: map[string]string{"repro.txt": repro}, Run: run})
		}
		if model == "third" {
			found = append(found, flow.Repro{Title: "this feels fragile",
				Files: map[string]string{"repro.txt": wolf}, Run: run})
		}
		said.Findings[label] = found
	}
	text, err := json.Marshal(said)
	fmt.Printf("Here is what I found.\n%s\n", text)
	return err
}
