//go:build linux || darwin

package main

import (
	"context"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestDetachedSessionAndProcessGroup(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	isolate(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if pgid != cmd.Process.Pid {
		t.Fatalf("agent was not isolated: pgid=%d pid=%d", pgid, cmd.Process.Pid)
	}
	killTree(cmd)
	_ = cmd.Wait()
	if err := syscall.Kill(-pgid, 0); err == nil {
		t.Fatal("process group survived cancellation")
	}
}
func TestCommandDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	code, _ := execute(ctx, exec.Command("sleep", "30"))
	if code != 124 {
		t.Fatal(code)
	}
}
