// Package config reads sluice.toml. Anything missing or misspelled is an error.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Roles are the four agents that take a task through build and review.
var Roles = []string{"builder_a", "builder_b", "reviewer_1", "reviewer_2"}

type Queue struct {
	Remote       string   `toml:"remote"`
	Main         string   `toml:"main"`
	MaxBatch     int      `toml:"max_batch"`
	GateRetries  int      `toml:"gate_retries"`
	FlakeRetries int      `toml:"flake_retries"`
	Core         []string `toml:"core"`
}

type Check struct {
	Name string   `toml:"name"`
	Run  []string `toml:"run"`
	// Work finds how much the check says it did: the sum of its group, or the number of matches
	// if it has none.
	Work string `toml:"work"`
	// MinWork is the least that counts. Below it the check fails, whatever its exit code.
	MinWork int `toml:"min_work"`
}

type Gate struct {
	Workflow       string   `toml:"workflow"`
	Required       []string `toml:"required"`
	TimeoutMinutes int      `toml:"timeout_minutes"`
	Parallel       bool     `toml:"parallel"`
	Checks         []Check  `toml:"checks"`
}

type Agent struct {
	Model string   `toml:"model"`
	Cmd   []string `toml:"cmd"`
}

type Flow struct {
	MaxRounds           int      `toml:"max_rounds"`
	AgentTimeoutMinutes int      `toml:"agent_timeout_minutes"`
	ReproTimeoutSeconds int      `toml:"repro_timeout_seconds"`
	Quick               []string `toml:"quick"`   // gate checks a candidate must pass before review
	Sandbox             []string `toml:"sandbox"` // optional OS sandbox wrapper ("auto" or command prefix)
}

type Project struct {
	Charter  string   `toml:"charter"`
	MayTouch []string `toml:"may_touch"`
}

type Target struct {
	Path  string   `toml:"path"`
	Tests []string `toml:"tests"`
}

type Mutation struct {
	Copy           []string `toml:"copy"`
	Sample         int      `toml:"sample"`
	TimeoutSeconds int      `toml:"timeout_seconds"`
	Invalid        string   `toml:"invalid"` // output of a planted bug that does not even compile
	Targets        []Target `toml:"targets"`
}

type Prove struct {
	Files []string `toml:"files"`
}

type Bench struct {
	Rounds    int                 `toml:"rounds"`
	Tolerance map[string]float64  `toml:"tolerance"`
	Cases     map[string][]string `toml:"cases"`
}

type Evals struct {
	Alpha         float64 `toml:"alpha"`
	MinTrials     int     `toml:"min_trials"`
	AutonomyFloor float64 `toml:"autonomy_floor"`
	MaxSkillWords int     `toml:"max_skill_words"`
}

// Config is all of sluice.toml. Prove, mutation and bench may be left out by a project that has
// no use for them.
type Config struct {
	Root     string             `toml:"-"`
	Queue    Queue              `toml:"queue"`
	Gate     Gate               `toml:"gate"`
	Flow     Flow               `toml:"flow"`
	Agents   map[string]Agent   `toml:"agents"`
	Projects map[string]Project `toml:"projects"`
	Mutation Mutation           `toml:"mutation"`
	Prove    Prove              `toml:"prove"`
	Bench    Bench              `toml:"bench"`
	Evals    Evals              `toml:"evals"`
}

var (
	optional     = []string{"mutation", "prove", "bench"}
	optionalKeys = []string{"queue.flake_retries", "gate.parallel", "flow.sandbox"}
)

// Parse reads the text of a sluice.toml that lives in root.
func Parse(text, root string) (*Config, error) {
	config := &Config{Root: root}
	meta, err := toml.Decode(text, config)
	if err != nil {
		return nil, fmt.Errorf("sluice.toml: %w", err)
	}
	if extra := meta.Undecoded(); len(extra) > 0 {
		return nil, fmt.Errorf("sluice.toml: unknown key %s", extra[0])
	}
	if gap := missing(meta, reflect.TypeFor[Config]()); gap != "" {
		return nil, fmt.Errorf("sluice.toml has no %s", gap)
	}
	return config, config.sane()
}

// missing names the first key that a table lacks. An optional table is all there or not at all.
func missing(meta toml.MetaData, kind reflect.Type, path ...string) string {
	for i := range kind.NumField() {
		key := kind.Field(i).Tag.Get("toml")
		here := append(slices.Clone(path), key)
		full := strings.Join(here, ".")
		switch {
		case key == "-", len(path) == 0 && slices.Contains(optional, key) && !meta.IsDefined(key):
		case slices.Contains(optionalKeys, full) && !meta.IsDefined(here...):
		case !meta.IsDefined(here...):
			return full
		case kind.Field(i).Type.Kind() == reflect.Struct:
			if gap := missing(meta, kind.Field(i).Type, here...); gap != "" {
				return gap
			}
		}
	}
	return ""
}

func (c *Config) sane() error {
	if len(c.Gate.Required) == 0 || len(c.Gate.Checks) == 0 {
		return fmt.Errorf("a gate with no systems or no checks would pass everything")
	}
	for _, check := range c.Gate.Checks {
		if check.Name == "" || len(check.Run) == 0 || check.Work == "" {
			return fmt.Errorf("check %q needs a name, run and work", check.Name)
		}
		if check.MinWork < 1 {
			return fmt.Errorf("check %q: min_work must be at least 1", check.Name)
		}
	}
	for name, agent := range c.Agents {
		if agent.Model == "" || len(agent.Cmd) == 0 {
			return fmt.Errorf("agent %q needs a model and a cmd", name)
		}
	}
	for _, target := range c.Mutation.Targets {
		if target.Path == "" || len(target.Tests) == 0 {
			return fmt.Errorf("mutation target %q needs a path and tests", target.Path)
		}
	}
	if c.Queue.MaxBatch < 1 {
		return fmt.Errorf("max_batch must be at least 1")
	}
	if c.Queue.FlakeRetries < 0 {
		return fmt.Errorf("flake_retries must be at least 0")
	}
	if c.Flow.MaxRounds < 1 || c.Flow.MaxRounds > 2 {
		return fmt.Errorf("max_rounds must be 1 or 2")
	}
	return nil
}

// Independent requires four roles held by four different models: nobody reviews work from their
// own model.
func (c *Config) Independent() error {
	held := map[string]string{}
	for _, role := range Roles {
		agent, ok := c.Agents[role]
		if !ok {
			return fmt.Errorf("no agent configured for %s", role)
		}
		if other, taken := held[agent.Model]; taken {
			return fmt.Errorf("builders and reviewers must be four different models: %s and %s are both %s",
				other, role, agent.Model)
		}
		held[agent.Model] = role
	}
	return nil
}

// Load reads sluice.toml in root.
func Load(root string) (*Config, error) {
	text, err := os.ReadFile(filepath.Join(root, "sluice.toml"))
	if err != nil {
		return nil, err
	}
	return Parse(string(text), root)
}

// Find loads the sluice.toml here or in the nearest folder above.
func Find(dir string) (*Config, error) {
	for {
		if _, err := os.Stat(filepath.Join(dir, "sluice.toml")); err == nil {
			return Load(dir)
		}
		if filepath.Dir(dir) == dir {
			return nil, fmt.Errorf("no sluice.toml here or above. `sluice init` makes one")
		}
		dir = filepath.Dir(dir)
	}
}
