//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNPMShimDoesNotUseShell(t *testing.T) {
	d := t.TempDir()
	t.Setenv("PATH", d)
	if err := os.WriteFile(filepath.Join(d, "codex.cmd"), []byte("@echo off"), 0600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(d, "node_modules", "@openai", "codex", "bin", "codex.js")
	if err := os.MkdirAll(filepath.Dir(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := write(script, ""); err != nil {
		t.Fatal(err)
	}
	if err := write(filepath.Join(d, "node.exe"), ""); err != nil {
		t.Fatal(err)
	}
	prompt := "quotes \" & echo injected %PATH%\nnext"
	cmd, err := agentCommand("codex", "exec", prompt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cmd.Path, "node.exe") || cmd.Args[1] != script || cmd.Args[3] != prompt {
		t.Fatalf("unsafe or damaged arguments: %v", cmd.Args)
	}
	if err := write(filepath.Join(d, "agy.cmd"), "@echo off"); err != nil {
		t.Fatal(err)
	}
	if _, err := agentCommand("agy", "-p", prompt); err == nil {
		t.Fatal("unknown command wrapper must be rejected")
	}
}
