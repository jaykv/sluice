package gate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/proc"
	"github.com/jaykv/sluice/internal/queue"
	"github.com/jaykv/sluice/internal/remote"
)

// Local runs every check in a clean checkout of the exact commit, on this system only.
type Local struct {
	Config *config.Config
	Say    func(string)
}

func (g Local) Verdict(sha string) queue.Verdict {
	verdict := queue.Unknown
	repo := git.Repo{Root: g.Config.Root}
	base, err := repo.Run("merge-base", remote.Seen+g.Config.Queue.Main, sha)
	if err == nil {
		err = repo.Checkout(sha, func(dir string) error {
			limit := time.Duration(g.Config.Gate.TimeoutMinutes) * time.Minute
			cmd := []string{proc.Self(), "check", "--sha", sha, "--base", base}
			switch result := proc.Run(cmd, dir, nil, limit, ""); {
			case result.TimedOut:
			case result.Code == 0:
				verdict = queue.Green
			case result.Code == 1:
				verdict = queue.Red
				g.Say(result.Out)
			default:
				g.Say(result.Out)
			}
			return nil
		})
	}
	if err != nil {
		g.Say("gate: " + err.Error())
		return queue.Unknown
	}
	return verdict
}

// Job is what GitHub says about one job of a run.
type Job struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	HeadSHA    string `json:"head_sha"`
}

// JudgeJobs fails closed: green needs a success from every required system, on this exact commit.
//
// Only a real failure blames the change. Missing, skipped, cancelled, timed out or run on another
// commit all mean the gate did not answer.
func JudgeJobs(jobs []Job, sha string, required []string) queue.Verdict {
	verdict := queue.Green
	for _, system := range required {
		found := false
		for _, job := range jobs {
			if job.Name != "gate ("+system+")" || job.HeadSHA != sha {
				continue
			}
			found = true
			if job.Conclusion == "failure" {
				return queue.Red
			}
			if job.Conclusion != "success" {
				verdict = queue.Unknown
			}
		}
		if !found {
			verdict = queue.Unknown
		}
	}
	return verdict
}

// API calls GitHub: a method, a path under the API's root, a body or nil, and where the answer goes.
type API func(method, path string, body, answer any) error

// GitHubAPI signs in with GH_TOKEN or GITHUB_TOKEN, or else with the token of a signed-in gh.
func GitHubAPI() (API, error) {
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	if token == "" {
		out, err := exec.Command("gh", "auth", "token").Output()
		if err != nil {
			return nil, fmt.Errorf("set GH_TOKEN, or sign in with `gh auth login`")
		}
		token = strings.TrimSpace(string(out))
	}
	root := os.Getenv("GITHUB_API_URL")
	if root == "" {
		root = "https://api.github.com"
	}
	client := &http.Client{Timeout: time.Minute}
	return func(method, path string, body, answer any) error {
		var send io.Reader
		if body != nil {
			text, err := json.Marshal(body)
			if err != nil {
				return err
			}
			send = bytes.NewReader(text)
		}
		request, err := http.NewRequest(method, root+"/"+path, send)
		if err != nil {
			return err
		}
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("Authorization", "Bearer "+token)
		reply, err := client.Do(request)
		if err != nil {
			return err
		}
		defer reply.Body.Close()
		text, err := io.ReadAll(reply.Body)
		if err != nil {
			return err
		}
		if reply.StatusCode >= 300 {
			return fmt.Errorf("%s %s: %s: %s", method, path, reply.Status, strings.TrimSpace(string(text)))
		}
		if answer == nil {
			return nil
		}
		return json.Unmarshal(text, answer)
	}, nil
}

// GitHub pushes the exact commit to candidate/<sha>, starts the workflow there and reads the jobs.
type GitHub struct {
	Config     *config.Config
	Repository string // owner/name
	API        API
	Poll       time.Duration
	Say        func(string)
}

type workflowRun struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	URL    string `json:"html_url"`
}

func (g GitHub) workflow() string {
	return "repos/" + g.Repository + "/actions/workflows/" + g.Config.Gate.Workflow
}

func (g GitHub) runs(sha string) ([]workflowRun, error) {
	var answer struct {
		Runs []workflowRun `json:"workflow_runs"`
	}
	path := g.workflow() + "/runs?head_sha=" + sha + "&event=workflow_dispatch&per_page=50"
	err := g.API("GET", path, nil, &answer)
	return answer.Runs, err
}

func (g GitHub) Verdict(sha string) queue.Verdict {
	repo, branch := git.Repo{Root: g.Config.Root}, "candidate/"+sha
	if _, err := repo.Run("push", "--quiet", "--force", g.Config.Queue.Remote, sha+":refs/heads/"+branch); err != nil {
		g.Say("gate: " + err.Error())
		return queue.Unknown
	}
	defer func() {
		if _, err := repo.Run("push", "--quiet", g.Config.Queue.Remote, ":refs/heads/"+branch); err != nil {
			g.Say("gate: " + branch + " is still there, delete it by hand: " + err.Error())
		}
	}()
	verdict, err := g.ask(sha, branch)
	if err != nil {
		g.Say("gate: " + err.Error())
		return queue.Unknown
	}
	return verdict
}

func (g GitHub) ask(sha, branch string) (queue.Verdict, error) {
	before, err := g.runs(sha)
	if err != nil {
		return queue.Unknown, err
	}
	start := map[string]any{"ref": branch, "inputs": map[string]string{"sha": sha}}
	if err := g.API("POST", g.workflow()+"/dispatches", start, nil); err != nil {
		return queue.Unknown, err
	}
	deadline := time.Now().Add(time.Duration(g.Config.Gate.TimeoutMinutes) * time.Minute)
	for time.Now().Before(deadline) {
		runs, err := g.runs(sha)
		if err != nil {
			return queue.Unknown, err
		}
		at := slices.IndexFunc(runs, func(run workflowRun) bool {
			return !slices.ContainsFunc(before, func(old workflowRun) bool { return old.ID == run.ID })
		})
		if at >= 0 && runs[at].Status == "completed" {
			var answer struct {
				Jobs []Job `json:"jobs"`
			}
			path := fmt.Sprintf("repos/%s/actions/runs/%d/jobs?per_page=100", g.Repository, runs[at].ID)
			if err := g.API("GET", path, nil, &answer); err != nil {
				return queue.Unknown, err
			}
			g.Say("gate: " + runs[at].URL)
			return JudgeJobs(answer.Jobs, sha, g.Config.Gate.Required), nil
		}
		time.Sleep(g.Poll)
	}
	return queue.Unknown, fmt.Errorf("no result for %s in %d minutes", sha, g.Config.Gate.TimeoutMinutes)
}
