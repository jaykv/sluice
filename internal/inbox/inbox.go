// Package inbox manages pending human decisions (decisions/*.toml) and raw ideas (ideas/*.toml)
// that sit upstream of tasks/*.toml. Resolving a decision records an eval case so agents learn
// once and stop asking the same question.
package inbox

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/jaykv/sluice/internal/eval"
)

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Decision is an open question that skills and autonomy could not settle alone.
type Decision struct {
	ID          string   `toml:"-" json:"id"`
	Title       string   `toml:"title" json:"title"`
	Summary     string   `toml:"summary" json:"summary"`
	Skill       string   `toml:"skill" json:"skill"`
	Area        string   `toml:"area" json:"area"`
	Situation   string   `toml:"situation" json:"situation"`
	Options     []string `toml:"options" json:"options"`
	Recommended int      `toml:"recommended" json:"recommended"` // 1-based index into Options
	Evidence    string   `toml:"evidence" json:"evidence,omitempty"`
	Bot         string   `toml:"bot" json:"bot,omitempty"` // e.g. "Researcher", "Research"
	CreatedAt   string   `toml:"created_at" json:"created_at,omitempty"`
}

// Idea is a raw request or link before it becomes a machine-checkable task.
type Idea struct {
	ID        string   `toml:"-" json:"id"`
	Title     string   `toml:"title" json:"title"`
	Source    string   `toml:"source" json:"source,omitempty"`
	Project   string   `toml:"project" json:"project"`
	Stage     string   `toml:"stage" json:"stage"` // backlog, research, formalize, ready, dropped
	Notes     string   `toml:"notes" json:"notes,omitempty"`
	DoneWhen  []string `toml:"done_when" json:"done_when,omitempty"`
	CreatedAt string   `toml:"created_at" json:"created_at,omitempty"`
}

// LoadDecisions reads all pending decisions from decisions/*.toml.
func LoadDecisions(root string) ([]Decision, error) {
	paths, err := filepath.Glob(filepath.Join(root, "decisions", "*.toml"))
	if err != nil {
		return nil, err
	}
	slices.Sort(paths)
	var out []Decision
	for _, p := range paths {
		var d Decision
		if _, err := toml.DecodeFile(p, &d); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		d.ID = strings.TrimSuffix(filepath.Base(p), ".toml")
		out = append(out, d)
	}
	return out, nil
}

// Resolve records the user's choice as an eval case for the decision's skill and removes the
// pending decision file. choice is 1-based into d.Options.
func Resolve(root, id string, choice int, because string) (string, error) {
	if !validID.MatchString(id) {
		return "", fmt.Errorf("invalid decision id %q", id)
	}
	pendingPath := filepath.Join(root, "decisions", id+".toml")
	var d Decision
	if _, err := toml.DecodeFile(pendingPath, &d); err != nil {
		return "", err
	}
	d.ID = id
	if choice < 1 || choice > len(d.Options) {
		return "", fmt.Errorf("choice %d out of range 1..%d", choice, len(d.Options))
	}
	if strings.TrimSpace(because) == "" {
		because = "approved via inbox"
	}
	// Count existing cases to decide open (1 in 3) vs held-out.
	existing, _ := eval.LoadCases(root, d.Skill)
	split := eval.HeldOut
	if len(existing)%3 == 0 {
		split = eval.Open
	}
	casePath := filepath.Join(root, "evals", "cases", d.Skill, id+".toml")
	if err := os.MkdirAll(filepath.Dir(casePath), 0o755); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "area = %q\n", d.Area)
	fmt.Fprintf(&b, "split = %q\n", split)
	fmt.Fprintf(&b, "situation = %q\n", d.Situation)
	b.WriteString("options = [\n")
	for _, opt := range d.Options {
		fmt.Fprintf(&b, "  %q,\n", opt)
	}
	b.WriteString("]\n")
	fmt.Fprintf(&b, "answer = %d\n", choice)
	fmt.Fprintf(&b, "because = %q\n", because)
	if err := os.WriteFile(casePath, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	if err := os.Remove(pendingPath); err != nil {
		return "", err
	}
	return filepath.ToSlash(filepath.Join("evals", "cases", d.Skill, id+".toml")), nil
}

// LoadIdeas reads all ideas from ideas/*.toml.
func LoadIdeas(root string) ([]Idea, error) {
	paths, err := filepath.Glob(filepath.Join(root, "ideas", "*.toml"))
	if err != nil {
		return nil, err
	}
	slices.Sort(paths)
	var out []Idea
	for _, p := range paths {
		var idea Idea
		if _, err := toml.DecodeFile(p, &idea); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		idea.ID = strings.TrimSuffix(filepath.Base(p), ".toml")
		if idea.Stage == "" {
			idea.Stage = "backlog"
		}
		out = append(out, idea)
	}
	return out, nil
}

// SaveIdea writes a new idea into ideas/<id>.toml.
func SaveIdea(root string, idea Idea) (Idea, error) {
	if idea.ID == "" {
		idea.ID = slug(idea.Title)
	}
	if !validID.MatchString(idea.ID) {
		return idea, fmt.Errorf("invalid idea id %q", idea.ID)
	}
	if strings.TrimSpace(idea.Title) == "" {
		return idea, fmt.Errorf("idea needs a title")
	}
	if idea.Project == "" {
		idea.Project = "feature"
	}
	if idea.Stage == "" {
		idea.Stage = "backlog"
	}
	if idea.CreatedAt == "" {
		idea.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	dir := filepath.Join(root, "ideas")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return idea, err
	}
	path := filepath.Join(dir, idea.ID+".toml")
	var b strings.Builder
	fmt.Fprintf(&b, "title = %q\n", idea.Title)
	if idea.Source != "" {
		fmt.Fprintf(&b, "source = %q\n", idea.Source)
	}
	fmt.Fprintf(&b, "project = %q\n", idea.Project)
	fmt.Fprintf(&b, "stage = %q\n", idea.Stage)
	if idea.Notes != "" {
		fmt.Fprintf(&b, "notes = %q\n", idea.Notes)
	}
	if len(idea.DoneWhen) > 0 {
		b.WriteString("done_when = [\n")
		for _, d := range idea.DoneWhen {
			fmt.Fprintf(&b, "  %q,\n", d)
		}
		b.WriteString("]\n")
	}
	fmt.Fprintf(&b, "created_at = %q\n", idea.CreatedAt)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return idea, err
	}
	return idea, nil
}

// PromoteIdea turns an idea into a runnable tasks/<id>.toml and removes the idea file.
func PromoteIdea(root, id string) (string, error) {
	if !validID.MatchString(id) {
		return "", fmt.Errorf("invalid idea id %q", id)
	}
	ideaPath := filepath.Join(root, "ideas", id+".toml")
	var idea Idea
	if _, err := toml.DecodeFile(ideaPath, &idea); err != nil {
		return "", err
	}
	doneWhen := idea.DoneWhen
	if len(doneWhen) == 0 {
		doneWhen = []string{"all gate checks pass with a test covering the change"}
	}
	goal := idea.Notes
	if strings.TrimSpace(goal) == "" {
		goal = idea.Title
	}
	taskDir := filepath.Join(root, "tasks")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		return "", err
	}
	taskPath := filepath.Join(taskDir, id+".toml")
	var b strings.Builder
	fmt.Fprintf(&b, "title = %q\n", idea.Title)
	fmt.Fprintf(&b, "project = %q\n", idea.Project)
	fmt.Fprintf(&b, "goal = %q\n", goal)
	b.WriteString("done_when = [\n")
	for _, d := range doneWhen {
		fmt.Fprintf(&b, "  %q,\n", d)
	}
	b.WriteString("]\n")
	if err := os.WriteFile(taskPath, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	if err := os.Remove(ideaPath); err != nil {
		return "", err
	}
	return filepath.ToSlash(filepath.Join("tasks", id+".toml")), nil
}

// UpdateIdeaStage updates an idea's stage, notes, and done_when criteria.
func UpdateIdeaStage(root, id, stage, notes string, doneWhen []string) (Idea, error) {
	if !validID.MatchString(id) {
		return Idea{}, fmt.Errorf("invalid idea id %q", id)
	}
	path := filepath.Join(root, "ideas", id+".toml")
	var idea Idea
	if _, err := toml.DecodeFile(path, &idea); err != nil {
		return Idea{}, err
	}
	idea.ID = id
	if stage != "" {
		idea.Stage = stage
	}
	if notes != "" {
		idea.Notes = notes
	}
	if doneWhen != nil {
		idea.DoneWhen = doneWhen
	}
	return SaveIdea(root, idea)
}

func slug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	dash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return fmt.Sprintf("idea-%d", time.Now().Unix())
	}
	return out
}
