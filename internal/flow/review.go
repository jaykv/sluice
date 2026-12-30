package flow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jaykv/sluice/internal/eval"
	"github.com/jaykv/sluice/internal/proc"
)

// Repro is files to add to a clean copy of the project, and a command that shows the bug there.
type Repro struct {
	Title string            `json:"title"`
	Files map[string]string `json:"files,omitempty"`
	Run   []string          `json:"run"`
}

func (r Repro) same(other Repro) bool {
	a, _ := json.Marshal(r)
	b, _ := json.Marshal(other)
	return string(a) == string(b)
}

// Review is what one reviewer said, by label.
type Review struct {
	Findings map[string][]Repro `json:"findings"`
	Prefer   string             `json:"prefer"`
}

// ParseReview gives nil if any part is missing. A review we cannot read is not an approval.
func ParseReview(text string, labels []string) *Review {
	last, ok := eval.LastJSON(text)
	if !ok {
		return nil
	}
	var parts map[string]json.RawMessage
	var review Review
	if json.Unmarshal(last, &parts) != nil || parts["prefer"] == nil || json.Unmarshal(last, &review) != nil {
		return nil
	}
	for _, label := range labels {
		repros, given := review.Findings[label]
		if !given || repros == nil || slices.ContainsFunc(repros, func(r Repro) bool { return r.Title == "" }) {
			return nil
		}
	}
	if !slices.Contains(labels, review.Prefer) {
		review.Prefer = ""
	}
	return &review
}

// Confirmed runs a repro in dir. Exit 1 shows the bug, 0 does not, and anything else is a broken
// repro. It has to show it twice, so a flaky one does not count.
func Confirmed(repro Repro, dir string, limit time.Duration) bool {
	return ConfirmedIn(repro, dir, limit, nil)
}

// ConfirmedIn runs a repro in dir, optionally wrapped in an OS sandbox.
func ConfirmedIn(repro Repro, dir string, limit time.Duration, sandbox []string) bool {
	if len(repro.Run) == 0 {
		return false
	}
	root, err := os.OpenRoot(dir) // refuses to leave dir, through links too
	if err != nil {
		return false
	}
	defer root.Close()
	for name, content := range repro.Files {
		name = filepath.FromSlash(name)
		if root.MkdirAll(filepath.Dir(name), 0o755) != nil || root.WriteFile(name, []byte(content), 0o644) != nil {
			return false
		}
	}
	cmd, err := proc.WrapSandbox(sandbox, proc.Fill(repro.Run), dir)
	if err != nil {
		return false
	}
	for range 2 {
		if proc.Run(cmd, dir, proc.AgentEnv(), limit, "").Code != 1 {
			return false
		}
	}
	return true
}
