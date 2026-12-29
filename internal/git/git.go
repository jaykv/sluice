// Package git is git plumbing. Nothing here needs a checkout except Checkout.
package git

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// QueueIdentity signs what the queue commits.
const QueueIdentity = "sluice-queue <queue@sluice.invalid>"

// Repo is a repository on this machine. Env is added to the environment of each command.
type Repo struct {
	Root string
	Env  []string
}

// Raw runs git and reports its exit code instead of failing on it.
func (r Repo) Raw(stdin string, args ...string) (code int, out, problem string) {
	command := exec.Command("git", args...)
	command.Dir = r.Root
	command.Env = append(os.Environ(), r.Env...)
	command.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return 127, "", err.Error()
		}
		return exit.ExitCode(), stdout.String(), strings.TrimSpace(stderr.String())
	}
	return 0, stdout.String(), strings.TrimSpace(stderr.String())
}

func (r Repo) feed(stdin string, args ...string) (string, error) {
	code, out, problem := r.Raw(stdin, args...)
	if code != 0 {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), problem)
	}
	return strings.TrimSpace(out), nil
}

// Run gives what git printed, without the space around it.
func (r Repo) Run(args ...string) (string, error) { return r.feed("", args...) }

func (r Repo) Lines(args ...string) ([]string, error) {
	out, err := r.Run(args...)
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

func (r Repo) OK(args ...string) bool {
	code, _, _ := r.Raw("", args...)
	return code == 0
}

// Object stores text and returns its id.
func (r Repo) Object(text string) (string, error) {
	return r.feed(text, "hash-object", "-w", "--stdin")
}

// OneFileTree is a tree holding a single file.
func (r Repo) OneFileTree(name, blob string) (string, error) {
	return r.feed("100644 blob "+blob+"\t"+name+"\n", "mktree")
}

// CommitTree makes a commit whose SHA depends only on what is given here, so a retry rebuilds the
// same one. No parent makes a root commit, and no date means now.
func (r Repo) CommitTree(tree, parent, message, author, date string) (string, error) {
	name, email, _ := strings.Cut(strings.TrimSuffix(author, ">"), " <")
	by := r
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		by.Env = append(by.Env, "GIT_"+who+"_NAME="+name, "GIT_"+who+"_EMAIL="+email)
		if date != "" {
			by.Env = append(by.Env, "GIT_"+who+"_DATE="+date)
		}
	}
	args := []string{"commit-tree", tree, "-F", "-"}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	return by.feed(message, args...)
}

func (r Repo) Head() (string, error)              { return r.Run("rev-parse", "HEAD") }
func (r Repo) Tree(commit string) (string, error) { return r.Run("rev-parse", commit+"^{tree}") }
func (r Repo) Date(commit string) (string, error) { return r.Run("log", "-1", "--format=%aI", commit) }

// Replay cherry-picks commit onto another without a checkout. It returns "" if they conflict.
func (r Repo) Replay(commit, onto string) (string, error) {
	code, out, problem := r.Raw("", "merge-tree", "--write-tree", "--no-messages",
		"--merge-base="+commit+"^", onto, commit)
	if code == 1 {
		return "", nil
	}
	if code != 0 {
		return "", fmt.Errorf("git merge-tree: %s", problem)
	}
	message, err := r.Run("log", "-1", "--format=%B", commit)
	if err != nil {
		return "", err
	}
	date, err := r.Date(commit)
	if err != nil {
		return "", err
	}
	message += "\nSluice-Submission: " + commit + "\n"
	return r.CommitTree(strings.Fields(out)[0], onto, message, QueueIdentity, date)
}

// Trailers are the `Name: value` lines that end a commit message.
func (r Repo) Trailers(commit string) (map[string]string, error) {
	lines, err := r.Lines("log", "-1", "--format=%(trailers:only,unfold)", commit)
	found := map[string]string{}
	for _, line := range lines {
		name, value, _ := strings.Cut(line, ": ")
		found[name] = strings.TrimSpace(value)
	}
	return found, err
}

// Export writes the files of a commit with no history: nothing in there says who wrote them.
func (r Repo) Export(commit, to string) error {
	code, out, problem := r.Raw("", "archive", "--format=tar", commit)
	if code != 0 {
		return fmt.Errorf("git archive: %s", problem)
	}
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(to) // nothing in the archive can write outside this folder
	if err != nil {
		return err
	}
	defer root.Close()
	for files := tar.NewReader(strings.NewReader(out)); ; {
		header, err := files.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := extract(root, header, files); err != nil {
			return err
		}
	}
}

func extract(root *os.Root, header *tar.Header, from io.Reader) error {
	name := filepath.FromSlash(header.Name)
	switch header.Typeflag {
	case tar.TypeDir:
		return root.MkdirAll(name, 0o755)
	case tar.TypeSymlink:
		return root.Symlink(header.Linkname, name)
	case tar.TypeReg:
		if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if header.Mode&0o100 != 0 {
			mode = 0o755
		}
		file, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		if _, err := io.Copy(file, from); err != nil {
			file.Close()
			return err
		}
		return file.Close()
	}
	return nil
}

// Checkout runs use in a clean checkout of a commit, and takes it away afterwards.
func (r Repo) Checkout(commit string, use func(dir string) error) error {
	return Scratch(func(space string) error {
		dir := filepath.Join(space, "tree")
		if _, err := r.Run("worktree", "add", "--detach", "--quiet", dir, commit); err != nil {
			return err
		}
		defer func() {
			r.OK("worktree", "remove", "--force", dir)
			r.OK("worktree", "prune")
		}()
		return use(dir)
	})
}

// Scratch runs use in a new empty folder, and takes it away afterwards.
func Scratch(use func(dir string) error) error {
	dir, err := os.MkdirTemp("", "sluice-")
	if err != nil {
		return err
	}
	defer Remove(dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real // macOS keeps its temporary folder behind a link
	}
	return use(dir)
}

// Remove deletes a folder, read-only git objects included.
func Remove(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err == nil {
			os.Chmod(path, 0o700) // Windows will not delete a read-only file
		}
		return nil
	})
	return os.RemoveAll(dir)
}
