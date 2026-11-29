//go:build unix

package runtime

import (
	"os"
	"os/exec"
	"syscall"
)

// setMediaProcGroup puts a media CLI subprocess in its own process group and
// kills the entire group on context cancellation so grandchildren holding
// stdout/stderr pipes cannot outlive a cancelled turn.
func setMediaProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// openRegularFile opens real with O_NONBLOCK so a FIFO cannot block the tool
// goroutine before f.Stat verifies it is a regular file (WS-3, b3-017).
func openRegularFile(real string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(real, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if fi, serr := os.Stat(real); serr == nil && !fi.Mode().IsRegular() {
			return nil, fi, nil
		}
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, fi, nil
	}
	return f, fi, nil
}
