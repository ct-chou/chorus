//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"syscall"
)

func command(path string, args ...string) *exec.Cmd { return exec.Command(path, args...) }

// A new session prevents agy's terminal probes from triggering job-control stops.
// The whole process group is terminated on timeout, including subprocesses.
func isolate(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
func console() (*os.File, *os.File, error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	return f, f, err
}
