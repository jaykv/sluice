//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

// killTree makes a timeout end the command's children too, by giving them a group of their own.
func killTree(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
}
