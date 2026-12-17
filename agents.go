package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var names = []string{"claude", "codex", "agy"}

func validAgent(s string) bool {
	for _, n := range names {
		if n == s {
			return true
		}
	}
	return false
}
func agentCommand(name string, args ...string) (*exec.Cmd, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("%s is not installed or is not on PATH", name)
	}
	if runtime.GOOS == "windows" && (strings.EqualFold(filepath.Ext(path), ".cmd") || strings.EqualFold(filepath.Ext(path), ".bat")) {
		// Resolve known npm layouts without executing a command shell. In particular,
		// &, %, quotes and newlines in questions stay data, never shell instructions.
		entries := map[string]string{"codex": "@openai/codex/bin/codex.js", "claude": "@anthropic-ai/claude-code/cli.js"}
		entry, ok := entries[name]
		if !ok {
			return nil, fmt.Errorf("install a native %s executable; unsupported Windows command wrapper", name)
		}
		script := filepath.Join(filepath.Dir(path), "node_modules", filepath.FromSlash(entry))
		if _, err := os.Stat(script); err != nil {
			return nil, fmt.Errorf("cannot resolve %s npm wrapper; reinstall its CLI or use a native executable", name)
		}
		node := filepath.Join(filepath.Dir(path), "node.exe")
		if _, err := os.Stat(node); err != nil {
			node, err = exec.LookPath("node.exe")
			if err != nil {
				return nil, fmt.Errorf("Node.js is required for the installed %s npm CLI", name)
			}
		}
		return command(node, append([]string{script}, args...)...), nil
	}
	return command(path, args...), nil
}
func printArgs(name, mode, prompt, dir string, seconds int) []string {
	switch name {
	case "claude":
		tools := ""
		if mode == "project" {
			tools = "Read,Glob,Grep"
		}
		return []string{"-p", "--tools", tools, "--strict-mcp-config", "--output-format", "text", prompt}
	case "codex":
		return []string{"exec", "--sandbox", "read-only", "--skip-git-repo-check", "--color", "never", prompt}
	default:
		return []string{"--sandbox", "--print-timeout", fmt.Sprintf("%ds", seconds), "--log-file", filepath.Join(dir, "agy.log"), "--output-format", "text", "-p", prompt}
	}
}

const (
	// Safely below Windows CreateProcessW's 32,767 UTF-16 code-unit command-line
	// limit (leaving generous room for executable path, flags, and quoting) and
	// Linux's 128 KiB per-argument MAX_ARG_STRLEN limit.
	maxWindowsPromptUTF16 = 20000
	maxUnixPromptBytes    = 100000
)

// argvPromptGOOS is runtime.GOOS in production and overridden in tests to
// exercise Windows argv overflow handling on any OS.
var argvPromptGOOS = runtime.GOOS

func promptFitsArgv(goos, prompt string) bool {
	if goos == "windows" {
		units := 0
		for _, r := range prompt {
			if r > 0xFFFF {
				units += 2 // UTF-16 surrogate pair
			} else {
				units++
			}
			if r == '"' || r == '\\' {
				units++ // conservative margin for Windows command-line escaping
			}
			if units > maxWindowsPromptUTF16 {
				return false
			}
		}
		return true
	}
	return len(prompt) <= maxUnixPromptBytes
}

// printCommand constructs a non-interactive assistant invocation that never
// truncates long prompts or discussions. Short prompts stay discrete CLI
// arguments; prompts exceeding the OS argv budget switch to stdin (claude,
// codex) or a saved prompt file inside dir exposed via --add-dir (agy).
func printCommand(name, mode, prompt, dir string, seconds int) (*exec.Cmd, error) {
	if promptFitsArgv(argvPromptGOOS, prompt) {
		return agentCommand(name, printArgs(name, mode, prompt, dir, seconds)...)
	}
	switch name {
	case "claude":
		tools := ""
		if mode == "project" {
			tools = "Read,Glob,Grep"
		}
		cmd, err := agentCommand(name, "-p", "--tools", tools, "--strict-mcp-config", "--output-format", "text")
		if err != nil {
			return nil, err
		}
		cmd.Stdin = strings.NewReader(prompt)
		return cmd, nil
	case "codex":
		cmd, err := agentCommand(name, "exec", "--sandbox", "read-only", "--skip-git-repo-check", "--color", "never", "-")
		if err != nil {
			return nil, err
		}
		cmd.Stdin = strings.NewReader(prompt)
		return cmd, nil
	default:
		promptPath := filepath.Join(dir, "agy-prompt.txt")
		if err := write(promptPath, prompt); err != nil {
			return nil, err
		}
		pointer := fmt.Sprintf("Read and follow the complete prompt and context saved in %s, then respond directly. Do not mention that file path in your answer.", promptPath)
		return agentCommand(name, "--sandbox", "--add-dir", dir, "--print-timeout", fmt.Sprintf("%ds", seconds), "--log-file", filepath.Join(dir, "agy.log"), "--output-format", "text", "-p", pointer)
	}
}
func chatArgs(name, dir, seed string) []string {
	switch name {
	case "claude":
		return []string{"--add-dir", dir, "--", seed}
	case "codex":
		return []string{"--sandbox", "read-only", "--", seed}
	default:
		return []string{"--sandbox", "--add-dir", dir, "--prompt-interactive", seed}
	}
}
func loginArgs(name string, device bool) []string {
	switch name {
	case "claude":
		return []string{"auth", "login"}
	case "codex":
		if device {
			return []string{"login", "--device-auth"}
		}
		return []string{"login"}
	default:
		if device {
			return []string{"login", "--no-browser"}
		}
		return []string{"login"}
	}
}
func statusArgs(name string) []string {
	switch name {
	case "claude":
		return []string{"auth", "status"}
	case "codex":
		return []string{"login", "status"}
	default:
		return []string{"login", "--status"}
	}
}

// Context cancellation always terminates the isolated process tree, never just
// the wrapper. No shell timeout/setsid binaries are needed on Unix.
func execute(ctx context.Context, cmd *exec.Cmd) (int, error) {
	isolate(cmd)
	if err := ctx.Err(); err != nil {
		return 130, err
	}
	if err := cmd.Start(); err != nil {
		return 127, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return 0, nil
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), err
		}
		return 1, err
	case <-ctx.Done():
		killTree(cmd)
		<-done
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return 124, ctx.Err()
		}
		return 130, ctx.Err()
	}
}

type Health struct{ Name, State string }

func health(ctx context.Context, name string) Health {
	cmd, err := agentCommand(name, statusArgs(name)...)
	if err != nil {
		return Health{name, "Not installed / unavailable"}
	}
	// Never print raw auth output: some CLIs include account identifiers.
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	code, _ := execute(ctx, cmd)
	switch code {
	case 0:
		return Health{name, "Ready"}
	case 1:
		return Health{name, "Sign-in needed"}
	default:
		return Health{name, "Check failed (run login or doctor again)"}
	}
}
func allHealth(ctx context.Context, names []string) []Health {
	ch := make(chan Health, len(names))
	for _, n := range names {
		go func(n string) { ch <- health(ctx, n) }(n)
	}
	by := map[string]Health{}
	for range names {
		h := <-ch
		by[h.Name] = h
	}
	var out []Health
	for _, n := range names {
		out = append(out, by[n])
	}
	return out
}
func authFailure(text string) bool {
	s := strings.ToLower(text)
	// Only used after a failed command. A background MCP auth warning in an
	// otherwise successful answer must not trigger an account-login flow.
	for _, v := range []string{"not logged in", "not authenticated", "authentication required", "please log in", "please login", "please sign in", "login required", "token expired", "token has expired", "invalid authentication"} {
		if strings.Contains(s, v) {
			return true
		}
	}
	return false
}

// installLinks are the official install pages shown in the browser UI. agy has
// no public page.
var installLinks = map[string]string{
	"claude": "https://code.claude.com/docs/en/setup",
	"codex":  "https://developers.openai.com/codex/cli/",
}

// runAttached runs an interactive command on the given console. It is not
// isolated: sign-in needs the foreground terminal. On cancellation it asks the
// command to stop and kills it if it has not exited after a short grace period.
func runAttached(ctx context.Context, cmd *exec.Cmd, in, out *os.File) error {
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		interruptAttached(cmd)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		return ctx.Err()
	}
}
