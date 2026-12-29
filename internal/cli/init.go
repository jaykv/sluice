package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// placed is something this program carries, and where it goes in a project.
type placed struct{ from, to string }

// laid is what every project gets.
var laid = []placed{
	{"template/sluice.toml", "sluice.toml"},
	{"template/AGENTS.md", "AGENTS.md"},
	{".agents/skills", ".agents/skills"},
	{"evals", "evals"},
	{"projects", "projects"},
	{"template/tasks", "tasks"},
}

func runInit(c *call) (int, error) {
	actions := c.Bool("github-actions", false, "also write the workflows for a gate on GitHub Actions")
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	items := laid
	if *actions {
		items = append(slices.Clone(laid), placed{"template/workflows", ".github/workflows"})
	}
	wrote, kept := 0, 0
	for _, item := range items {
		err := fs.WalkDir(c.app.Assets, item.from, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			to := filepath.FromSlash(path.Join(item.to, strings.TrimPrefix(name, item.from)))
			text, err := fs.ReadFile(c.app.Assets, name)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			text = []byte(strings.ReplaceAll(string(text), "SLUICE_VERSION_HERE", c.app.Version))
			file, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if errors.Is(err, fs.ErrExist) {
				fmt.Println("kept  " + filepath.ToSlash(to) + ", which was there already")
				kept++
				return nil
			}
			if err != nil {
				return err
			}
			defer file.Close()
			wrote++
			_, err = file.Write(text)
			return err
		})
		if err != nil {
			return 0, err
		}
	}
	fmt.Printf("wrote %d files, kept %d. Next: put your own checks in sluice.toml, then `sluice check`\n", wrote, kept)
	return exitOK, nil
}
