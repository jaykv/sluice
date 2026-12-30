// Package proc runs commands. Placeholders like {sluice} are filled in, so commands work anywhere.
package proc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Result of a command. Out holds what it printed, errors included.
type Result struct {
	Code     int
	Out      string
	TimedOut bool
	Duration time.Duration
}

// Self is this program, for checks that call it.
func Self() string {
	path, err := os.Executable()
	if err != nil {
		return "sluice"
	}
	return path
}

// Fill replaces {sluice} and each {name} given as a pair of name and value.
func Fill(cmd []string, pairs ...string) []string {
	old := []string{"{sluice}", Self()}
	for i := 0; i < len(pairs); i += 2 {
		old = append(old, "{"+pairs[i]+"}", pairs[i+1])
	}
	replacer := strings.NewReplacer(old...) // one pass: a value is never searched for placeholders
	filled := make([]string, len(cmd))
	for i, part := range cmd {
		filled[i] = replacer.Replace(part)
	}
	return filled
}

// AgentEnv is the environment for agents and for code they wrote: no signing key, no GitHub token.
func AgentEnv() []string {
	var env []string
next:
	for _, item := range os.Environ() {
		for _, secret := range []string{"SLUICE_", "GH_", "GITHUB_", "ACTIONS_"} {
			if strings.HasPrefix(strings.ToUpper(item), secret) {
				continue next
			}
		}
		env = append(env, item)
	}
	return env
}

// Run waits for a command and everything it started. A nil env means this process's own.
func Run(cmd []string, dir string, env []string, timeout time.Duration, stdin string) Result {
	started := time.Now()
	if len(cmd) == 0 {
		return Result{Code: 127, Out: "no command"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	var out bytes.Buffer
	command.Dir, command.Env, command.Stdout, command.Stderr = dir, env, &out, &out
	command.Stdin = strings.NewReader(stdin)
	killTree(command)
	command.WaitDelay = 5 * time.Second
	err := command.Run()
	elapsed := time.Since(started)
	text := strings.ToValidUTF8(strings.ReplaceAll(out.String(), "\r\n", "\n"), "\uFFFD")
	if ctx.Err() != nil {
		return Result{Code: 124, Out: text, TimedOut: true, Duration: elapsed}
	}
	var exit *exec.ExitError
	switch {
	case err == nil || errors.Is(err, exec.ErrWaitDelay):
		return Result{Code: 0, Out: text, Duration: elapsed}
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		return Result{Code: exit.ExitCode(), Out: text, Duration: elapsed}
	case errors.As(err, &exit):
		return Result{Code: 125, Out: text + err.Error(), Duration: elapsed} // ended by a signal
	}
	return Result{Code: 127, Out: err.Error(), Duration: elapsed}
}
