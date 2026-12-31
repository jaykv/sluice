// Package serve exposes the sluice factory over a local HTTP + SSE JSON API for sluice-ui and
// other clients. State still has one owner: every mutation goes through sluice's Go packages.
package serve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/eval"
	"github.com/jaykv/sluice/internal/flow"
	"github.com/jaykv/sluice/internal/gate"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/inbox"
	"github.com/jaykv/sluice/internal/queue"
	"github.com/jaykv/sluice/internal/remote"
	"github.com/jaykv/sluice/internal/skill"
)

// Summary is the morning briefing header.
type Summary struct {
	Landed           int    `json:"landed"`
	Bounced          int    `json:"bounced"`
	Flaky            int    `json:"flaky"`
	Reverts          int    `json:"reverts"`
	PendingDecisions int    `json:"pending_decisions"`
	OpenIdeas        int    `json:"open_ideas"`
	ActiveTasks      int    `json:"active_tasks"`
	ReproHitRate     int    `json:"repro_hit_rate"`
	TotalAgentSec    int64  `json:"total_agent_sec"`
	GateSummary      string `json:"gate_summary"`
}

// ProjectInfo describes one of the cooperating factory projects.
type ProjectInfo struct {
	Name     string   `json:"name"`
	Charter  string   `json:"charter"`
	MayTouch []string `json:"may_touch"`
}

// TaskView is a task file combined with its live queue/ledger status.
type TaskView struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Project  string   `json:"project"`
	Goal     string   `json:"goal"`
	DoneWhen []string `json:"done_when"`
	Priority int      `json:"priority"`
	Status   string   `json:"status"`
	Reason   string   `json:"reason,omitempty"`
}

// WallView is one deterministic check in the gate.
type WallView struct {
	Name    string `json:"name"`
	MinWork int    `json:"min_work"`
	Work    int    `json:"work"`
	Status  string `json:"status"` // "pass", "fail", "idle"
	Note    string `json:"note,omitempty"`
	Quick   bool   `json:"quick"`
}

// SkillView is one skill file with its eval receipt and autonomy areas.
type SkillView struct {
	Name       string            `json:"name"`
	Words      int               `json:"words"`
	MaxWords   int               `json:"max_words"`
	Text       string            `json:"text"`
	Status     string            `json:"status"` // "ship", "untested", "stale", "drop"
	RuleCount  int               `json:"rule_count"`
	CaseCount  int               `json:"case_count"`
	Autonomy   []AutonomyArea    `json:"autonomy,omitempty"`
	Problems   []string          `json:"problems,omitempty"`
}

// AutonomyArea is one area's earned autonomy status.
type AutonomyArea struct {
	Area   string `json:"area"`
	Agreed int    `json:"agreed"`
	Total  int    `json:"total"`
	Bound  int    `json:"bound_pct"`
	Decide bool   `json:"decide"`
}

// State is the full snapshot served to sluice-ui.
type State struct {
	Demo      bool             `json:"demo"`
	Repo      string           `json:"repo"`
	Branch    string           `json:"branch"`
	Head      string           `json:"head"`
	UpdatedAt string           `json:"updated_at"`
	Summary   Summary          `json:"summary"`
	Projects  []ProjectInfo    `json:"projects"`
	Decisions []inbox.Decision `json:"decisions"`
	Ideas     []inbox.Idea     `json:"ideas"`
	Tasks     []TaskView       `json:"tasks"`
	Runs      []flow.Outcome   `json:"runs"`
	Ledger    []queue.Event    `json:"ledger"`
	Walls     []WallView       `json:"walls"`
	Skills    []SkillView      `json:"skills"`
}

// Server serves the sluice API for either a live repository or an in-memory demo.
type Server struct {
	Config *config.Config
	Demo   bool

	mu        sync.Mutex
	demoState *State
	lastWalls map[string]gate.Outcome
	clients   map[chan struct{}]struct{}
}

// New creates a Server. When demo is true, cfg may be nil.
func New(cfg *config.Config, demo bool) *Server {
	s := &Server{
		Config:    cfg,
		Demo:      demo,
		lastWalls: map[string]gate.Outcome{},
		clients:   map[chan struct{}]struct{}{},
	}
	if demo {
		st := demoSnapshot()
		s.demoState = &st
	}
	return s
}

// Handler returns the HTTP handler with CORS headers for local UI development.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("POST /api/decisions/{id}/resolve", s.handleResolveDecision)
	mux.HandleFunc("POST /api/ideas", s.handleCreateIdea)
	mux.HandleFunc("POST /api/ideas/{id}/stage", s.handleUpdateIdeaStage)
	mux.HandleFunc("POST /api/ideas/{id}/promote", s.handlePromoteIdea)
	mux.HandleFunc("POST /api/skills/{name}", s.handleUpdateSkill)
	mux.HandleFunc("POST /api/check", s.handleCheck)
	mux.HandleFunc("POST /api/queue/cycle", s.handleQueueCycle)
	return cors(mux)
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.clients {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	st, err := s.Snapshot()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.clients[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, ch)
		s.mu.Unlock()
	}()

	send := func() {
		st, err := s.Snapshot()
		if err != nil {
			return
		}
		raw, err := json.Marshal(st)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", raw)
		flusher.Flush()
	}

	send()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ch:
			send()
		case <-ticker.C:
			send()
		}
	}
}

func (s *Server) handleResolveDecision(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Choice  int    `json:"choice"`
		Because string `json:"because"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.Demo {
		s.mu.Lock()
		idx := slices.IndexFunc(s.demoState.Decisions, func(d inbox.Decision) bool { return d.ID == id })
		if idx < 0 {
			s.mu.Unlock()
			writeErr(w, http.StatusNotFound, fmt.Errorf("decision %q not found", id))
			return
		}
		d := s.demoState.Decisions[idx]
		s.demoState.Decisions = slices.Delete(s.demoState.Decisions, idx, idx+1)
		s.demoState.Summary.PendingDecisions = len(s.demoState.Decisions)
		for i := range s.demoState.Skills {
			if s.demoState.Skills[i].Name == d.Skill {
				s.demoState.Skills[i].CaseCount++
			}
		}
		s.mu.Unlock()
		s.notify()
		writeJSON(w, http.StatusOK, map[string]string{"saved": "evals/cases/" + d.Skill + "/" + id + ".toml"})
		return
	}
	saved, err := inbox.Resolve(s.Config.Root, id, req.Choice, req.Because)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.notify()
	writeJSON(w, http.StatusOK, map[string]string{"saved": saved})
}

func (s *Server) handleCreateIdea(w http.ResponseWriter, r *http.Request) {
	var idea inbox.Idea
	if err := json.NewDecoder(r.Body).Decode(&idea); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(idea.Title) == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("title is required"))
		return
	}
	if s.Demo {
		s.mu.Lock()
		if idea.ID == "" {
			idea.ID = fmt.Sprintf("idea-%d", len(s.demoState.Ideas)+1)
		}
		if idea.Project == "" {
			idea.Project = "feature"
		}
		if idea.Stage == "" {
			idea.Stage = "backlog"
		}
		idea.CreatedAt = time.Now().UTC().Format(time.RFC3339)
		s.demoState.Ideas = append([]inbox.Idea{idea}, s.demoState.Ideas...)
		s.demoState.Summary.OpenIdeas = len(s.demoState.Ideas)
		s.mu.Unlock()
		s.notify()
		writeJSON(w, http.StatusCreated, idea)
		return
	}
	saved, err := inbox.SaveIdea(s.Config.Root, idea)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.notify()
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handlePromoteIdea(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Demo {
		s.mu.Lock()
		idx := slices.IndexFunc(s.demoState.Ideas, func(i inbox.Idea) bool { return i.ID == id })
		if idx < 0 {
			s.mu.Unlock()
			writeErr(w, http.StatusNotFound, fmt.Errorf("idea %q not found", id))
			return
		}
		idea := s.demoState.Ideas[idx]
		s.demoState.Ideas = slices.Delete(s.demoState.Ideas, idx, idx+1)
		s.demoState.Summary.OpenIdeas = len(s.demoState.Ideas)
		doneWhen := idea.DoneWhen
		if len(doneWhen) == 0 {
			doneWhen = []string{"all gate checks pass"}
		}
		s.demoState.Tasks = append([]TaskView{{
			ID: idea.ID, Title: idea.Title, Project: idea.Project, Goal: idea.Notes,
			DoneWhen: doneWhen, Priority: 1, Status: "open",
		}}, s.demoState.Tasks...)
		s.demoState.Summary.ActiveTasks = len(s.demoState.Tasks)
		s.mu.Unlock()
		s.notify()
		writeJSON(w, http.StatusOK, map[string]string{"task": "tasks/" + id + ".toml"})
		return
	}
	path, err := inbox.PromoteIdea(s.Config.Root, id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.notify()
	writeJSON(w, http.StatusOK, map[string]string{"task": path})
}

func (s *Server) handleUpdateSkill(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.Demo {
		s.mu.Lock()
		for i := range s.demoState.Skills {
			if s.demoState.Skills[i].Name == name {
				s.demoState.Skills[i].Text = req.Text
				s.demoState.Skills[i].Words = len(strings.Fields(req.Text))
				s.demoState.Skills[i].Status = "stale"
				s.mu.Unlock()
				s.notify()
				writeJSON(w, http.StatusOK, s.demoState.Skills[i])
				return
			}
		}
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, fmt.Errorf("skill %q not found", name))
		return
	}
	path := filepath.Join(s.Config.Root, skill.Folder, name, "SKILL.md")
	if _, err := os.Stat(path); err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("skill %q not found", name))
		return
	}
	if err := os.WriteFile(path, []byte(req.Text), 0o644); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.notify()
	writeJSON(w, http.StatusOK, map[string]string{"updated": name})
}

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	if s.Demo {
		s.mu.Lock()
		for i := range s.demoState.Walls {
			s.demoState.Walls[i].Status = "pass"
			s.demoState.Walls[i].Note = "ok"
		}
		s.mu.Unlock()
		s.notify()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "walls": s.demoState.Walls})
		return
	}
	repo := git.Repo{Root: s.Config.Root}
	base, err := gate.MergeBase(repo, s.Config.Queue)
	if err != nil {
		base, _ = repo.Head()
	}
	var outcomes []gate.Outcome
	ok := true
	err = gate.Run(s.Config, s.Config.Root, base, nil, func(o gate.Outcome) {
		outcomes = append(outcomes, o)
		if !o.OK {
			ok = false
		}
		s.mu.Lock()
		s.lastWalls[o.Name] = o
		s.mu.Unlock()
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.notify()
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "outcomes": outcomes})
}

func (s *Server) handleUpdateIdeaStage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Stage    string   `json:"stage"`
		Notes    string   `json:"notes"`
		DoneWhen []string `json:"done_when"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.Demo {
		s.mu.Lock()
		idx := slices.IndexFunc(s.demoState.Ideas, func(i inbox.Idea) bool { return i.ID == id })
		if idx < 0 {
			s.mu.Unlock()
			writeErr(w, http.StatusNotFound, fmt.Errorf("idea %q not found", id))
			return
		}
		if req.Stage != "" {
			s.demoState.Ideas[idx].Stage = req.Stage
		}
		if req.Notes != "" {
			s.demoState.Ideas[idx].Notes = req.Notes
		}
		if req.DoneWhen != nil {
			s.demoState.Ideas[idx].DoneWhen = req.DoneWhen
		}
		updated := s.demoState.Ideas[idx]
		s.mu.Unlock()
		s.notify()
		writeJSON(w, http.StatusOK, updated)
		return
	}
	updated, err := inbox.UpdateIdeaStage(s.Config.Root, id, req.Stage, req.Notes, req.DoneWhen)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.notify()
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleQueueCycle(w http.ResponseWriter, r *http.Request) {
	if s.Demo {
		s.mu.Lock()
		now := time.Now().UTC().Format(time.RFC3339)
		landed := 0
		for i := range s.demoState.Tasks {
			if s.demoState.Tasks[i].Status == "waiting" {
				t := &s.demoState.Tasks[i]
				t.Status = "landed"
				s.demoState.Summary.Landed++
				landed++
				s.demoState.Ledger = append([]queue.Event{{
					Event: "landed", ID: t.ID, Submission: "demo" + t.ID[:min(4, len(t.ID))],
					Base: s.demoState.Head, Main: "main-next", At: now,
				}}, s.demoState.Ledger...)
			}
		}
		active := 0
		for _, t := range s.demoState.Tasks {
			if t.Status != "landed" {
				active++
			}
		}
		s.demoState.Summary.ActiveTasks = active
		s.mu.Unlock()
		s.notify()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "landed": landed})
		return
	}
	writeErr(w, http.StatusBadRequest, fmt.Errorf("run `sluice queue --gate local` with SLUICE_ATTEST_KEY to land live commits"))
}

// Snapshot builds the current factory state.
func (s *Server) Snapshot() (State, error) {
	if s.Demo {
		s.mu.Lock()
		defer s.mu.Unlock()
		st := *s.demoState
		st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		return st, nil
	}
	cfg := s.Config
	repo := git.Repo{Root: cfg.Root}
	head, _ := repo.Head()
	if len(head) > 12 {
		head = head[:12]
	}
	branch, _ := repo.Run("rev-parse", "--abbrev-ref", "HEAD")

	origin := remote.New(cfg, nil)
	waiting, _ := origin.Waiting()
	ledger, _ := origin.Ledger()

	decisions, _ := inbox.LoadDecisions(cfg.Root)
	ideas, _ := inbox.LoadIdeas(cfg.Root)

	// Projects
	var projects []ProjectInfo
	for name, p := range cfg.Projects {
		projects = append(projects, ProjectInfo{Name: name, Charter: p.Charter, MayTouch: p.MayTouch})
	}
	slices.SortFunc(projects, func(a, b ProjectInfo) int { return strings.Compare(a.Name, b.Name) })

	// Tasks + status from ledger/waiting
	taskState := map[string]string{}
	taskReason := map[string]string{}
	landed, bounced, flaky := 0, 0, 0
	for _, e := range ledger {
		switch e.Event {
		case "landed":
			landed++
			taskState[e.ID] = "landed"
			taskReason[e.ID] = ""
		case "bounced":
			bounced++
			taskState[e.ID] = "bounced"
			taskReason[e.ID] = e.Reason
		case "flaky":
			flaky++
		}
	}
	for _, w := range waiting {
		taskState[w.ID] = "waiting"
		taskReason[w.ID] = ""
	}
	var tasks []TaskView
	taskPaths, _ := filepath.Glob(filepath.Join(cfg.Root, "tasks", "*.toml"))
	for _, p := range taskPaths {
		t, err := flow.LoadTask(p)
		if err != nil {
			continue
		}
		st := taskState[t.ID]
		if st == "" {
			st = "open"
		}
		tasks = append(tasks, TaskView{
			ID: t.ID, Title: t.Title, Project: t.Project, Goal: t.Goal,
			DoneWhen: t.DoneWhen, Priority: t.Priority, Status: st, Reason: taskReason[t.ID],
		})
	}
	slices.SortStableFunc(tasks, func(a, b TaskView) int { return a.Priority - b.Priority })

	// Runs from .sluice/runs/*.json
	var runs []flow.Outcome
	claimed, live := 0, 0
	var totalMs int64
	runPaths, _ := filepath.Glob(filepath.Join(cfg.Root, ".sluice", "runs", "*.json"))
	slices.Sort(runPaths)
	slices.Reverse(runPaths)
	for _, p := range runPaths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var o flow.Outcome
		if json.Unmarshal(raw, &o) != nil {
			continue
		}
		runs = append(runs, o)
		for _, r := range o.Rounds {
			claimed += r.Claimed
			live += len(r.Live)
			for _, st := range r.Stats {
				totalMs += st.DurationMs
			}
		}
	}

	// Walls
	s.mu.Lock()
	var walls []WallView
	for _, ch := range cfg.Gate.Checks {
		w := WallView{
			Name:    ch.Name,
			MinWork: ch.MinWork,
			Status:  "idle",
			Quick:   slices.Contains(cfg.Flow.Quick, ch.Name),
		}
		if last, ok := s.lastWalls[ch.Name]; ok {
			w.Work = last.Work
			w.Note = last.Note
			if last.OK {
				w.Status = "pass"
			} else {
				w.Status = "fail"
			}
		}
		walls = append(walls, w)
	}
	s.mu.Unlock()

	// Skills
	loadedSkills, _ := skill.Load(cfg.Root)
	var skills []SkillView
	for _, sk := range loadedSkills {
		cases, _ := eval.LoadCases(cfg.Root, sk.Name)
		receipt, _ := eval.ReadReceipt(cfg.Root, sk.Name)
		status := "untested"
		if receipt != nil {
			if receipt.After != sk.SHA() {
				status = "stale"
			} else {
				status = receipt.Decision
			}
		}
		skills = append(skills, SkillView{
			Name:      sk.Name,
			Words:     len(strings.Fields(sk.Text)),
			MaxWords:  cfg.Evals.MaxSkillWords,
			Text:      sk.Text,
			Status:    status,
			RuleCount: len(sk.Rules()),
			CaseCount: len(cases),
			Problems:  sk.Problems(cfg.Evals.MaxSkillWords),
		})
	}
	slices.SortFunc(skills, func(a, b SkillView) int { return strings.Compare(a.Name, b.Name) })

	reproRate := 0
	if claimed > 0 {
		reproRate = live * 100 / claimed
	}
	active := 0
	for _, t := range tasks {
		if t.Status != "landed" {
			active++
		}
	}

	return State{
		Demo:      false,
		Repo:      filepath.Base(cfg.Root),
		Branch:    branch,
		Head:      head,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Summary: Summary{
			Landed:           landed,
			Bounced:          bounced,
			Flaky:            flaky,
			PendingDecisions: len(decisions),
			OpenIdeas:        len(ideas),
			ActiveTasks:      active,
			ReproHitRate:     reproRate,
			TotalAgentSec:    totalMs / 1000,
			GateSummary:      fmt.Sprintf("%d checks (%v parallel)", len(walls), cfg.Gate.Parallel),
		},
		Projects:  projects,
		Decisions: nonNil(decisions),
		Ideas:     nonNil(ideas),
		Tasks:     nonNil(tasks),
		Runs:      nonNil(runs),
		Ledger:    nonNil(ledger),
		Walls:     nonNil(walls),
		Skills:    nonNil(skills),
	}, nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}
