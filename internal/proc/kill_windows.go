package proc

import (
	"os/exec"
	"strconv"
)

// killTree makes a timeout end the command's children too.
func killTree(command *exec.Cmd) {
	command.Cancel = func() error {
		pid := strconv.Itoa(command.Process.Pid)
		if exec.Command("taskkill", "/T", "/F", "/PID", pid).Run() == nil {
			return nil
		}
		return command.Process.Kill()
	}
}
