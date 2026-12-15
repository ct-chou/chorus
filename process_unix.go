//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"runtime"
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

// interruptAttached asks a foreground sign-in to stop. Only the command itself is
// signalled: it shares Chorus's process group. CLI launchers such as npm Codex
// forward SIGTERM to the real CLI, which SIGKILL could never reach.
func interruptAttached(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
}

// openBrowser shows a URL in the default browser, if there is a desktop.
func openBrowser(url string) {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", url).Start()
		return
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return
	}
	_ = exec.Command("xdg-open", url).Start()
}
func console() (*os.File, *os.File, error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	return f, f, err
}
