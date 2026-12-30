package proc

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The test binary plays the commands under test, so nothing else has to be installed.
func TestMain(m *testing.M) {
	switch os.Getenv("PLAY") {
	case "":
		os.Exit(m.Run())
	case "fail":
		fmt.Println("said")
		fmt.Fprintln(os.Stderr, "and complained")
		os.Exit(3)
	case "sleep":
		fmt.Println("started")
		time.Sleep(time.Minute)
	case "parent": // leaves a child behind that holds the output open
		child := []string{Self()}
		os.Setenv("PLAY", "sleep")
		Run(child, "", nil, time.Minute, "")
	}
}

func play(what string, limit time.Duration) Result {
	return Run([]string{Self()}, "", append(os.Environ(), "PLAY="+what), limit, "")
}

func TestRun(t *testing.T) {
	if got := play("fail", time.Minute); got.Code != 3 || got.TimedOut || got.Out != "said\nand complained\n" {
		t.Errorf("got %+v", got)
	}
	for _, cmd := range [][]string{nil, {"no-such-command-anywhere"}} {
		if got := Run(cmd, "", nil, time.Minute, ""); got.Code != 127 {
			t.Errorf("%v: got %+v", cmd, got)
		}
	}
}

func TestATimeoutEndsTheChildrenToo(t *testing.T) {
	for _, what := range []string{"sleep", "parent"} {
		started := time.Now()
		if got := play(what, time.Second); !got.TimedOut || got.Code == 0 {
			t.Errorf("%s: got %+v", what, got)
		}
		if took := time.Since(started); took > 20*time.Second {
			t.Errorf("%s: took %s", what, took)
		}
	}
}

func TestFill(t *testing.T) {
	got := Fill([]string{"{sluice}", "--x={model}", "{prompt}", "{other}"}, "model", "m", "prompt", "say {model}")
	if want := []string{Self(), "--x=m", "say {model}", "{other}"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestAgentsNeverSeeSecrets(t *testing.T) {
	for _, name := range []string{"SLUICE_ATTEST_KEY", "GH_TOKEN", "GITHUB_TOKEN", "ACTIONS_RUNTIME_TOKEN"} {
		t.Setenv(name, "secret-value")
	}
	t.Setenv("HARMLESS", "yes")
	env := strings.Join(AgentEnv(), "\n")
	if strings.Contains(env, "secret-value") || !strings.Contains(env, "HARMLESS=yes") {
		t.Error("the wrong things were let through")
	}
}

func TestDurationAndSandbox(t *testing.T) {
	if got := play("fail", time.Minute); got.Duration <= 0 {
		t.Errorf("expected positive duration, got %v", got.Duration)
	}
	cmd := []string{"echo", "hi"}
	plain, err := WrapSandbox(nil, cmd, "/tmp/work")
	if err != nil || !slices.Equal(plain, cmd) {
		t.Errorf("empty sandbox: got %v, %v", plain, err)
	}
	custom, err := WrapSandbox([]string{"wrap", "--dir={dir}", "--"}, cmd, "/tmp/work")
	if err != nil || !slices.Equal(custom, []string{"wrap", "--dir=/tmp/work", "--", "echo", "hi"}) {
		t.Errorf("custom sandbox: got %v, %v", custom, err)
	}
	found := func(bin string) (string, error) { return "/usr/bin/" + bin, nil }
	missing := func(bin string) (string, error) { return "", os.ErrNotExist }

	mac, err := autoSandbox(cmd, t.TempDir(), "darwin", found)
	if err != nil || len(mac) < 5 || mac[0] != "/usr/bin/sandbox-exec" || !strings.Contains(mac[2], "deny file-write*") {
		t.Errorf("darwin auto: got %v, %v", mac, err)
	}
	lin, err := autoSandbox(cmd, t.TempDir(), "linux", found)
	if err != nil || len(lin) < 6 || lin[0] != "/usr/bin/bwrap" {
		t.Errorf("linux auto: got %v, %v", lin, err)
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		if _, err := autoSandbox(cmd, t.TempDir(), goos, missing); err == nil {
			t.Errorf("%s with missing binary should fail closed", goos)
		}
	}
}
