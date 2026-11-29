//go:build unix

package mcp

import (
	"os/exec"
	"syscall"
)

func configureStdioCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killStdioProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// Kill the entire process group (-pid) so wrapper scripts (e.g. npx/sh)
	// cannot leave grandchild processes holding stdout open and deadlocking Close.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}
