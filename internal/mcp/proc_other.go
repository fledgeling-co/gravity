//go:build !unix

package mcp

import "os/exec"

func configureStdioCmd(cmd *exec.Cmd) {}

func killStdioProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
