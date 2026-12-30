package proc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// WrapSandbox wraps cmd in an OS-level sandbox rooted at dir when sandbox is configured.
//
// An empty sandbox leaves cmd unchanged. ["auto"] picks macOS sandbox-exec (Seatbelt) or Linux
// bwrap (bubblewrap) and fails closed if neither is installed. Any other slice is treated as a
// command prefix with {dir} expanded before appending cmd.
func WrapSandbox(sandbox, cmd []string, dir string) ([]string, error) {
	if len(sandbox) == 0 || len(cmd) == 0 {
		return cmd, nil
	}
	if len(sandbox) == 1 && sandbox[0] == "auto" {
		return autoSandbox(cmd, dir, runtime.GOOS, exec.LookPath)
	}
	prefix := Fill(sandbox, "dir", dir)
	return append(slices.Clone(prefix), cmd...), nil
}

func autoSandbox(cmd []string, dir, goos string, lookPath func(string) (string, error)) ([]string, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	switch goos {
	case "darwin":
		bin, err := lookPath("sandbox-exec")
		if err != nil {
			return nil, fmt.Errorf("sandbox auto: sandbox-exec not found on PATH")
		}
		profile := seatbeltProfile(absDir, os.Getenv("HOME"))
		return append([]string{bin, "-p", profile}, cmd...), nil
	case "linux":
		bin, err := lookPath("bwrap")
		if err != nil {
			return nil, fmt.Errorf("sandbox auto: bwrap (bubblewrap) not found on PATH")
		}
		args := []string{bin,
			"--ro-bind", "/", "/",
			"--dev", "/dev",
			"--proc", "/proc",
			"--tmpfs", "/tmp",
			"--bind", absDir, absDir,
			"--die-with-parent",
		}
		if home := os.Getenv("HOME"); home != "" {
			for _, secret := range []string{".ssh", ".aws", ".gnupg"} {
				p := filepath.Join(home, secret)
				if info, err := os.Stat(p); err == nil && info.IsDir() {
					args = append(args, "--tmpfs", p)
				}
			}
		}
		args = append(args, "--")
		return append(args, cmd...), nil
	default:
		return nil, fmt.Errorf("sandbox auto is not supported on %s; set a custom flow.sandbox wrapper or omit it", goos)
	}
}

func seatbeltProfile(dir, home string) string {
	esc := func(s string) string {
		return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
	}
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny file-write*)\n")
	for _, writable := range []string{dir, "/tmp", "/private/tmp", "/dev/null"} {
		fmt.Fprintf(&b, "(allow file-write* (subpath \"%s\"))\n", esc(writable))
	}
	if home != "" {
		for _, secret := range []string{".ssh", ".aws", ".gnupg"} {
			fmt.Fprintf(&b, "(deny file-read* (subpath \"%s\"))\n", esc(filepath.Join(home, secret)))
		}
	}
	return b.String()
}
