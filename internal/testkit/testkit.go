// Package testkit is what the tests share.
package testkit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/git"
)

// Root is this repository.
func Root() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// Config is this repository's own.
func Config(t testing.TB) *config.Config {
	t.Helper()
	settings, err := config.Load(Root())
	Must(t, err)
	return settings
}

func Must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Same fails the test unless got and want are deeply equal.
func Same(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

// Recorded reads what the first implementation of sluice, in Python, did on many random inputs.
func Recorded[T any](t testing.TB, name string) []T {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(Root(), "testdata", "parity", name+".json"))
	Must(t, err)
	var rows []T
	Must(t, json.Unmarshal(text, &rows))
	if len(rows) == 0 {
		t.Fatalf("nothing recorded in %s", name)
	}
	return rows
}

// Repo is a fresh repository with one commit, whatever this machine's git settings say.
func Repo(t testing.TB, files map[string]string) git.Repo {
	t.Helper()
	repo := git.Repo{Root: filepath.Join(Space(t), "work")}
	Must(t, os.MkdirAll(repo.Root, 0o755))
	for _, args := range [][]string{{"init", "--quiet", "-b", "main"}, {"config", "user.name", "t"},
		{"config", "user.email", "t@t.invalid"}, {"config", "commit.gpgsign", "false"},
		{"config", "core.autocrlf", "false"}} {
		Git(t, repo, args...)
	}
	Save(t, repo, files)
	return repo
}

// Space is a temporary folder that can hold git repositories, read-only files and all.
func Space(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sluice-test-")
	Must(t, err)
	t.Cleanup(func() { git.Remove(dir) })
	dir, err = filepath.EvalSymlinks(dir)
	Must(t, err)
	return dir
}

func Git(t testing.TB, repo git.Repo, args ...string) string {
	t.Helper()
	out, err := repo.Run(args...)
	Must(t, err)
	return out
}

// Save writes files and commits everything.
func Save(t testing.TB, repo git.Repo, files map[string]string) string {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(repo.Root, filepath.FromSlash(name))
		Must(t, os.MkdirAll(filepath.Dir(path), 0o755))
		Must(t, os.WriteFile(path, []byte(text), 0o644))
	}
	Git(t, repo, "add", "--all")
	Git(t, repo, "commit", "--quiet", "-m", "change")
	return Git(t, repo, "rev-parse", "HEAD")
}

const actAsSluice = "RUN_AS_SLUICE"

// Main lets a test binary stand in for sluice itself, for code that starts this program again.
func Main(m *testing.M, sluice func(args []string) int) {
	if os.Getenv(actAsSluice) != "" {
		os.Exit(sluice(os.Args[1:]))
	}
	os.Setenv(actAsSluice, "1")
	os.Exit(m.Run())
}
