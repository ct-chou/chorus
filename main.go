// Chorus asks independent assistants in parallel and opens a normal discussion.
package main

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed VERSION
var releaseVersion string

var version = strings.TrimSpace(releaseVersion)

const usage = `Chorus — your assistants, one conversation.

  chorus quickstart                 Show the first steps and an example
  chorus help                       List commands and options
  chorus "Your question"             Ask in plain language, then discuss
  chorus                            Open the browser UI (same as double-clicking)
  chorus ask                        Type a multiline question in the terminal; finish with a dot
  chorus setup                      Choose assistants, sign in, choose a host
  chorus doctor                     Check each assistant without sending a question
  chorus login claude|codex|agy      Sign in through the assistant's own CLI
  chorus history                    Browse saved questions and dates
  chorus resume [ID|latest]          Discuss saved answers without querying again
  chorus retry [ID|latest]           Retry only failed/missing answers, then discuss
  chorus rename ID|latest "Title"    Rename a saved chat (use "" to reset)
  chorus delete ID|latest            Permanently delete a saved question
  chorus ui                         Open the browser UI (options: --port, --no-open)
  chorus install                    Copy this executable into your user bin folder

Options (after the command, before or after your question)
  --mode general|project   General is default; project uses the current folder
  --host agy|claude|codex   Assistant hosting the discussion (saved by setup)
  --timeout SECONDS        Per-answer timeout, default 120; 0 means no limit
  --base-dir DIRECTORY     Where to save answers (or set CHORUS_DIR)
  --port PORT              Local port for chorus ui (0 chooses an open port)
  --no-open                Print the browser UI address without launching a browser
  --no-interactive         Save answers without login prompts or a discussion
  --device                 Browserless login for Codex or agy
  --keep-dir               Accepted for compatibility; answers are always kept
  -h, --help               Show this help
  --version                Show the version

Pipe a question into chorus, use '-' to read stdin, or use 'chorus ask' for a
question beginning with a command name. '--' ends option parsing.
Each assistant needs its own installed CLI and account. Chorus stores no tokens.
No plan mode is forced. Personal agent defaults and sandbox restrictions apply.
`

const quickStart = `Chorus quick start

1. Run chorus setup to choose your assistants, sign in,
   and choose who hosts your chat. Each assistant needs its own CLI.
2. Double-click Chorus, or run chorus, to open it in your browser.
   Or ask from the terminal: chorus "How can I build a reading habit?"
3. When the chat opens, ask a follow-up like "Which idea should I try first?"

Run chorus doctor to check your connections. If Claude needs to sign in,
run chorus login claude and then chorus retry to collect missing answers.
Use chorus resume to discuss saved answers again or chorus help for all options.

Running from an extracted folder? Use ./chorus on macOS or Linux and
.\chorus.exe in Windows PowerShell in place of chorus.
`

type Options struct {
	Command, Mode, Host, Base                             string
	Timeout, Port                                         int
	NoInteractive, Device, Help, Version, HostSet, NoOpen bool
	// Bare marks a launch with no command and no question, such as a double-click.
	Bare bool
	Args []string
}

// stdinInteractive reports whether stdin is a console or terminal rather than a
// pipe or file. Tests replace it.
var stdinInteractive = func() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func parse(args []string) (Options, error) {
	cfg, configErr := readConfig()
	if configErr != nil {
		cfg.Host = "agy"
	}
	o := Options{Command: "ask", Mode: "general", Host: cfg.Host, Base: baseDir(), Timeout: 120}
	explicit := false
	if len(args) > 0 {
		switch args[0] {
		case "help", "quickstart", "ask", "setup", "doctor", "login", "history", "resume", "retry", "rename", "delete", "install", "ui":
			o.Command = args[0]
			args = args[1:]
			explicit = true
		}
	}
	end := false
	for i := 0; i < len(args); i++ {
		s := args[i]
		if end {
			o.Args = append(o.Args, s)
			continue
		}
		switch s {
		case "--":
			end = true
		case "--mode", "--host", "--timeout", "--base-dir", "--port":
			if i+1 >= len(args) {
				return o, fmt.Errorf("%s needs a value", s)
			}
			i++
			v := args[i]
			switch s {
			case "--mode":
				o.Mode = v
			case "--host":
				o.Host = v
				o.HostSet = true
			case "--base-dir":
				o.Base = v
			case "--timeout":
				n, err := strconv.Atoi(v)
				if err != nil || n < 0 || n > 86400 {
					return o, fmt.Errorf("timeout must be 0–86400 seconds")
				}
				o.Timeout = n
			case "--port":
				n, err := strconv.Atoi(v)
				if err != nil || n < 0 || n > 65535 {
					return o, fmt.Errorf("port must be 0–65535")
				}
				o.Port = n
			}
		case "--no-open":
			o.NoOpen = true
		case "--no-interactive":
			o.NoInteractive = true
		case "--device":
			o.Device = true
		case "--keep-dir":
		case "-h", "--help":
			o.Help = true
		case "--version":
			o.Version = true
		default:
			if strings.HasPrefix(s, "-") && s != "-" {
				return o, fmt.Errorf("unknown option: %s", s)
			}
			o.Args = append(o.Args, s)
		}
	}
	// Decide before the settings check: the UI can show and repair broken settings.
	if !explicit && len(o.Args) == 0 && !o.NoInteractive && !o.Help && !o.Version && stdinInteractive() {
		o.Command = "ui"
		o.Bare = true
	}
	if o.Mode != "general" && o.Mode != "project" {
		return o, fmt.Errorf("mode must be general or project")
	}
	if !o.Help && !o.Version && (o.Command == "ask" || o.Command == "resume" || o.Command == "retry" || o.Command == "doctor") {
		if configErr != nil {
			return o, configErr
		}
		if o.HostSet && validAgent(o.Host) && !slices.Contains(cfg.Enabled, o.Host) {
			return o, fmt.Errorf("%s is disabled. Enable it with chorus setup", o.Host)
		}
	}
	if !validAgent(o.Host) {
		return o, fmt.Errorf("host must be agy, claude, or codex")
	}
	if o.Base == "" {
		return o, fmt.Errorf("base directory cannot be empty")
	}
	switch o.Command {
	case "help", "quickstart", "setup", "doctor", "history", "install", "ui":
		if len(o.Args) > 0 {
			return o, fmt.Errorf("%s does not accept positional arguments", o.Command)
		}
	case "login", "resume", "retry", "delete":
		if len(o.Args) > 1 {
			return o, fmt.Errorf("%s accepts at most one argument", o.Command)
		}
	}
	return o, nil
}

type App struct {
	in, out *os.File
	reader  *bufio.Reader
	output  io.Writer
}

func (a *App) say(format string, args ...any) { fmt.Fprintf(a.output, format+"\n", args...) }

// openTerminal is replaced in tests to simulate having no terminal.
var openTerminal = console

func (a *App) openConsole() error {
	if a.in != nil {
		return nil
	}
	in, out, err := openTerminal()
	if err != nil {
		return fmt.Errorf("this action needs a terminal; saved answers can be reopened with chorus resume")
	}
	a.in = in
	a.out = out
	a.reader = bufio.NewReader(in)
	return nil
}
func (a *App) close() {
	if a.in != nil {
		a.in.Close()
	}
	if a.out != nil && a.out != a.in {
		a.out.Close()
	}
}
func (a *App) answer(prompt string) string {
	if a.in == nil {
		return ""
	}
	fmt.Fprint(a.out, prompt)
	s, _ := a.reader.ReadString('\n')
	return strings.TrimSpace(s)
}
func (a *App) yes(prompt string) bool {
	v := strings.ToLower(a.answer(prompt + " [y/N] "))
	return v == "y" || v == "yes"
}
func (a *App) interactive(name string, args []string, cwd string) error {
	if err := a.openConsole(); err != nil {
		return err
	}
	cmd, err := agentCommand(name, args...)
	if err != nil {
		return err
	}
	cmd.Dir = cwd
	cmd.Stdin = a.in
	cmd.Stdout = a.out
	cmd.Stderr = a.out
	// Inherit the foreground terminal, unlike the isolated non-interactive jobs.
	return cmd.Run()
}
func main() { os.Exit(entry()) }
func entry() int {
	o, err := parse(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "Chorus:", err)
		return 2
	}
	switch {
	case o.Help:
		fmt.Print(usage)
	case o.Version:
		fmt.Println("Chorus", version)
	case o.Command == "help":
		fmt.Print(usage)
	case o.Command == "quickstart":
		fmt.Print(quickStart)
	default:
		return runCommand(o)
	}
	return 0
}

func runCommand(o Options) int {
	a := &App{output: os.Stdout}
	defer a.close()
	// Closing a Windows console sends SIGTERM; closing a macOS Terminal sends SIGHUP.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	err := a.run(ctx, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Chorus:", err)
		if errors.Is(err, context.Canceled) {
			return 130
		}
		a.holdOnError(o)
		return 1
	}
	return 0
}

// runIDFromPath returns the folder name of a question given by its full path.
// The path must be directly inside the storage folder; the comparison uses the
// folders themselves, so symlinks and letter case cannot point elsewhere.
func runIDFromPath(base, path, action string) (string, error) {
	outside := fmt.Errorf("chorus %s only %ss questions in %s", action, action, base)
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", outside
	}
	parent, err1 := os.Stat(filepath.Dir(abs))
	storage, err2 := os.Stat(base)
	if err1 != nil || err2 != nil || !os.SameFile(parent, storage) {
		return "", outside
	}
	return filepath.Base(abs), nil
}

// resolveRunID turns a question ID, "latest", or saved folder path into a
// validated run ID directly inside base.
func resolveRunID(base, raw, action string) (string, error) {
	id := raw
	if id == "latest" {
		runs, err := listRuns(base)
		if err != nil {
			return "", err
		}
		if len(runs) == 0 {
			return "", fmt.Errorf("no saved discussions yet")
		}
		id = filepath.Base(runs[0].Dir)
	} else if filepath.IsAbs(id) || strings.ContainsAny(id, `/\`) {
		folder, err := runIDFromPath(base, id, action)
		if err != nil {
			return "", err
		}
		id = folder
	}
	return id, nil
}

// renameCommand updates or clears the custom title of one saved chat.
func (a *App) renameCommand(o Options) error {
	if len(o.Args) < 2 {
		return fmt.Errorf(`rename needs a question ID (or latest) and a new title (use "" to reset)`)
	}
	rawTitle := strings.Join(o.Args[1:], " ")
	if _, err := normalizeTitle(rawTitle); err != nil {
		return err
	}
	id, err := resolveRunID(o.Base, o.Args[0], "rename")
	if err != nil {
		return err
	}
	dir, err := runDirIn(o.Base, id)
	if err != nil {
		return err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("no saved question %s; see chorus history", id)
	}
	if handled, saved, err := renameViaUI(o.Base, id, rawTitle); handled {
		if err != nil {
			return err
		}
		if saved == "" {
			a.say("Title reset.")
		} else {
			a.say("Renamed to: %s", saved)
		}
		return nil
	}
	saved, err := renameRun(dir, rawTitle)
	if err != nil {
		return err
	}
	if saved == "" {
		a.say("Title reset.")
	} else {
		a.say("Renamed to: %s", saved)
	}
	return nil
}

// deleteCommand permanently deletes one saved question after confirmation.
func (a *App) deleteCommand(o Options) error {
	if len(o.Args) != 1 {
		return fmt.Errorf("delete needs a question ID or latest")
	}
	id, err := resolveRunID(o.Base, o.Args[0], "delete")
	if err != nil {
		return err
	}
	dir, err := runDirIn(o.Base, id)
	if err != nil {
		return err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("no saved question %s; see chorus history", id)
	}
	needsTerminal := fmt.Errorf("delete needs confirmation; run it in a terminal")
	if o.NoInteractive {
		return needsTerminal
	}
	if err := a.openConsole(); err != nil {
		return needsTerminal
	}
	r, err := loadRun(dir)
	if err != nil {
		r = &Run{Question: "[Unavailable — check saved discussion files]"}
		if info, serr := os.Stat(dir); serr == nil {
			r.Created = info.ModTime()
		} else {
			return errRunNotFound
		}
	}
	q := []rune(strings.Join(strings.Fields(r.displayTitle()), " "))
	if len(q) > 90 {
		q = append(q[:90], '…')
	}
	a.say("%s  %s", r.Created.Local().Format("Jan 02 15:04"), string(q))
	a.say("This removes the question, its answers, retries and browser follow-up chat from Chorus.")
	a.say("Follow-up chats you had in the terminal are kept by the assistants themselves.")
	if !a.yes("Delete permanently?") {
		a.say("Kept.")
		return nil
	}
	if handled, err := deleteViaUI(o.Base, id); handled {
		if err != nil {
			return err
		}
		a.say("Deleted.")
		return nil
	}
	cleanupDeleted(o.Base)
	if err := deleteRun(o.Base, id); err != nil {
		return err
	}
	a.say("Deleted.")
	return nil
}

// holdOnError keeps a double-clicked window open long enough to read the error.
func (a *App) holdOnError(o Options) {
	if !o.Bare || a.openConsole() != nil {
		return
	}
	fmt.Fprint(a.out, "Press Enter to close.")
	_, _ = a.reader.ReadString('\n')
}
func (a *App) run(ctx context.Context, o Options) error {
	switch o.Command {
	case "install":
		return a.install()
	case "ui":
		return a.serveUI(ctx, o)
	case "setup":
		return a.setup(ctx, o)
	case "doctor":
		cfg, err := readConfig()
		if err != nil {
			return err
		}
		all := allHealth(ctx, cfg.Enabled)
		ready := 0
		for _, h := range all {
			a.say("%-8s %s", h.Name, h.State)
			if h.State == "Ready" {
				ready++
			}
		}
		a.say("Use chorus login NAME to reconnect, or chorus setup for installation guidance.")
		if ready < len(all) {
			return fmt.Errorf("some assistants need attention")
		}
		return nil
	case "login":
		if len(o.Args) != 1 || !validAgent(o.Args[0]) {
			return fmt.Errorf("use chorus login claude, codex, or agy")
		}
		if o.NoInteractive {
			return fmt.Errorf("login requires an interactive terminal")
		}
		return a.login(ctx, o.Args[0], o.Device)
	case "rename":
		return a.renameCommand(o)
	case "delete":
		return a.deleteCommand(o)
	case "history":
		runs, err := listRuns(o.Base)
		if err != nil {
			return err
		}
		if len(runs) == 0 {
			a.say("No saved questions yet. Try: chorus \"Your question\"")
			return nil
		}
		for _, r := range runs {
			q := strings.Join(strings.Fields(r.displayTitle()), " ")
			rr := []rune(q)
			if len(rr) > 90 {
				q = string(rr[:90]) + "…"
			}
			a.say("%s  %s  %s", r.ID, r.Created.Local().Format("Jan 02 15:04"), q)
		}
		return nil
	case "resume", "retry":
		id := "latest"
		if len(o.Args) > 0 {
			id = o.Args[0]
		}
		r, err := findRun(o.Base, id)
		if err != nil {
			return err
		}
		if err = workspace(r); err != nil {
			return err
		}
		cfg, err := readConfig()
		if err != nil {
			return err
		}
		allowed := r.eligible(cfg.Enabled)
		if o.HostSet && !slices.Contains(allowed, o.Host) {
			return fmt.Errorf("%s was not included in this discussion", o.Host)
		}
		if o.HostSet {
			r.Host = o.Host
		}
		if o.Command == "retry" {
			var failed []string
			for _, n := range allowed {
				v, ok := r.Results[n]
				if !ok || v.Code != 0 || v.Bytes == 0 {
					failed = append(failed, n)
				}
			}
			if len(failed) == 0 {
				a.say("No missing answers to retry among enabled assistants.")
			} else {
				r.Timeout = o.Timeout
				if !o.NoInteractive {
					_ = a.openConsole()
					a.reconnect(ctx, failed, o.Device)
				}
				for _, n := range failed {
					if err = archiveAttempt(r, n); err != nil {
						return err
					}
				}
				if err = a.fanout(ctx, r, failed); err != nil {
					return err
				}
			}
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = saveRun(r); err != nil {
			return err
		}
		a.showSummary(r)
		if o.NoInteractive {
			return nil
		}
		return a.handoff(ctx, r)
	default:
		return a.ask(ctx, o)
	}
}
func (a *App) login(ctx context.Context, name string, device bool) error {
	if err := a.interactive(name, loginArgs(name, device), ""); err != nil {
		return fmt.Errorf("%s sign-in did not finish: %w", name, err)
	}
	h := health(ctx, name)
	a.say("%s: %s", name, h.State)
	if h.State != "Ready" {
		return fmt.Errorf("could not confirm %s sign-in", name)
	}
	return nil
}
func (a *App) reconnect(ctx context.Context, agents []string, device bool) {
	for _, h := range allHealth(ctx, agents) {
		n := h.Name
		if h.State != "Ready" {
			a.say("%s: %s", n, h.State)
			if h.State == "Sign-in needed" && a.yes("Sign in to "+n+" now?") {
				if err := a.login(ctx, n, device); err != nil {
					a.say("%v", err)
				}
			}
		}
	}
}
func (a *App) setup(ctx context.Context, o Options) error {
	if o.NoInteractive {
		return fmt.Errorf("setup needs a terminal; use chorus doctor for a non-interactive check")
	}
	if err := a.openConsole(); err != nil {
		return err
	}
	a.say("Welcome to Chorus. Each assistant uses its own CLI and account.")
	a.say("Chorus does not install third-party software or store your passwords.")
	ready := map[string]bool{}
	cfg, err := readConfig()
	if err != nil {
		a.say("Could not read your settings. All assistants start off until you select them again.")
	}
	current := cfg.Enabled
	if o.HostSet && !slices.Contains(current, o.Host) {
		current = append(current, o.Host)
	}
	var enabled []string
	a.say("Choose who receives your questions. Press Enter to keep each setting.")
	for _, n := range names {
		on := slices.Contains(current, n)
		hint := "y/N"
		if on {
			hint = "Y/n"
		}
		for {
			reply := strings.ToLower(a.answer("Use " + n + "? [" + hint + "] "))
			if reply == "" || reply == "y" || reply == "yes" || reply == "n" || reply == "no" {
				if (reply == "" && on) || reply == "y" || reply == "yes" {
					enabled = append(enabled, n)
				}
				break
			}
			a.say("Please enter y or n.")
		}
	}
	if len(enabled) == 0 {
		return fmt.Errorf("choose at least one assistant. Your settings have not changed")
	}
	for _, h := range allHealth(ctx, enabled) {
		a.say("%-8s %s", h.Name, h.State)
		switch h.State {
		case "Ready":
			ready[h.Name] = true
		case "Sign-in needed":
			if a.yes("Sign in to " + h.Name + " now?") {
				if err := a.login(ctx, h.Name, o.Device); err != nil {
					a.say("%v", err)
				} else {
					ready[h.Name] = true
				}
			}
		default:
			switch h.Name {
			case "claude":
				a.say("Install Claude Code: https://code.claude.com/docs/en/setup")
			case "codex":
				a.say("Install Codex: https://developers.openai.com/codex/cli/")
			case "agy":
				a.say("Install the agy CLI from your Antigravity distribution and put it on PATH.")
			}
		}
	}
	chosen := o.Host
	if !slices.Contains(enabled, chosen) {
		chosen = enabled[0]
	}
	if len(enabled) > 1 {
		for {
			reply := strings.ToLower(a.answer("Who should host discussions? " + strings.Join(enabled, " / ") + " [" + chosen + "]: "))
			if reply == "" {
				break
			}
			if slices.Contains(enabled, reply) {
				chosen = reply
				break
			}
			a.say("Choose one of the enabled assistants.")
		}
	}
	if err := saveJSON(configFile(), Config{Host: chosen, Enabled: enabled}); err != nil {
		return err
	}
	a.say("Enabled assistants — %s. Chat host — %s.", strings.Join(enabled, ", "), chosen)
	if len(ready) == len(enabled) {
		a.say("You're ready. Try: chorus \"How can I build a reading habit?\"")
	} else {
		a.say("Preference saved. Install or sign in to the remaining assistants, then run chorus doctor. Available assistants can still answer.")
	}
	return nil
}
func (a *App) ask(ctx context.Context, o Options) error {
	query := strings.Join(o.Args, " ")
	if query == "-" || len(o.Args) == 0 {
		st, err := os.Stdin.Stat()
		if err != nil {
			return err
		}
		if query == "-" || st.Mode()&os.ModeCharDevice == 0 {
			b, err := io.ReadAll(os.Stdin)
			if err != nil {
				return err
			}
			query = string(b)
		} else {
			if o.NoInteractive {
				return fmt.Errorf("provide a question or pipe one into Chorus")
			}
			if err := a.openConsole(); err != nil {
				return err
			}
			a.say("Welcome to Chorus — ask your assistants, then discuss their answers.")
			if _, err := os.Stat(configFile()); os.IsNotExist(err) {
				if a.yes("Run first-time setup?") {
					if err := a.setup(ctx, o); err != nil {
						return err
					}
					cfg, err := readConfig()
					if err != nil {
						return err
					}
					o.Host = cfg.Host
				}
			}
			a.say("What would you like to ask? Use as many lines as you need; finish with a dot on its own line.")
			var lines []string
			for {
				line, err := a.reader.ReadString('\n')
				line = strings.TrimRight(line, "\r\n")
				if line == "." {
					break
				}
				if line != "" || err == nil {
					lines = append(lines, line)
				}
				if err != nil {
					break
				}
			}
			query = strings.Join(lines, "\n")
		}
	}
	if strings.TrimSpace(query) == "" {
		return fmt.Errorf("your question is empty")
	}
	// Windows command lines have a finite limit. Never silently truncate a question.
	if runtime.GOOS == "windows" && len([]rune(query)) > 8000 {
		return fmt.Errorf("this question is too long for Windows CLI arguments; keep it under 8000 characters")
	}
	abs, err := filepath.Abs(o.Base)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return err
	}
	now := time.Now().UTC()
	id := fmt.Sprintf("%s-%d", now.Format("20060102T150405.000000000Z"), os.Getpid())
	dir := filepath.Join(abs, id)
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	enabled := cfg.Enabled
	r := &Run{Assistants: enabled, ID: id, Dir: dir, Created: now, Question: query, Mode: o.Mode, Host: o.Host, Timeout: o.Timeout, Results: map[string]Result{}}
	if o.Mode == "project" {
		r.Workspace = cwd
	}
	if err = workspace(r); err != nil {
		return err
	}
	if err = write(filepath.Join(dir, "query.txt"), query+"\n"); err != nil {
		return err
	}
	if err = saveRun(r); err != nil {
		return err
	}
	a.say("Saved answers: %s", dir)
	if o.Mode == "general" {
		a.say("General questions — plain-language answers, without your project context.")
	} else {
		a.say("Project questions — using %s", cwd)
	}
	if !o.NoInteractive {
		if a.openConsole() == nil {
			a.reconnect(ctx, enabled, o.Device)
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = a.fanout(ctx, r, enabled); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Recover an expired login after a failed request without re-querying successes.
	if !o.NoInteractive && a.in != nil {
		for _, n := range enabled {
			v := r.Results[n]
			if v.State == "Sign-in needed" && a.yes(n+" needs sign-in. Reconnect and retry just this answer?") {
				if err := a.login(ctx, n, o.Device); err != nil {
					a.say("%v", err)
					continue
				}
				if err = archiveAttempt(r, n); err != nil {
					return err
				}
				if err = a.fanout(ctx, r, []string{n}); err != nil {
					return err
				}
			}
		}
	}
	a.showSummary(r)
	if o.NoInteractive {
		return nil
	}
	return a.handoff(ctx, r)
}
func (a *App) handoff(ctx context.Context, r *Run) error {
	if err := a.openConsole(); err != nil {
		return err
	}
	if err := workspace(r); err != nil {
		return err
	}
	preferred := r.Host
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	allowed := r.eligible(cfg.Enabled)
	if len(allowed) == 0 {
		return fmt.Errorf("no original assistant is enabled. Run chorus setup to re-enable one of %s", strings.Join(selected(r.Assistants), ", "))
	}
	all := allHealth(ctx, allowed)
	ready := map[string]bool{}
	for _, h := range all {
		ready[h.Name] = h.State == "Ready"
	}
	previous, hadResult := r.Results[preferred]
	if !ready[preferred] || (hadResult && previous.Code != 0) {
		a.say("%s is not ready to host the discussion.", preferred)
		var choices []string
		for _, n := range names {
			if ready[n] && n != preferred {
				choices = append(choices, n)
			}
		}
		if ready[preferred] {
			choices = append(choices, preferred)
		}
		if len(choices) == 0 {
			return fmt.Errorf("no assistant is signed in; run chorus login NAME, then chorus resume %s", r.ID)
		}
		chosen := a.answer("Use " + strings.Join(choices, " / ") + " instead? [" + choices[0] + "] (or cancel): ")
		if chosen == "" {
			chosen = choices[0]
		}
		if !ready[chosen] {
			return fmt.Errorf("discussion not opened; answers are saved")
		}
		r.Host = chosen
	}
	if err := write(filepath.Join(r.Dir, "synthesis.txt"), seedPrompt(r)); err != nil {
		return err
	}
	if err := saveRun(r); err != nil {
		return err
	}
	// Keep the interactive CLI argument short; the full seed is retained on disk.
	seed := "Read " + filepath.Join(r.Dir, "synthesis.txt") + " and follow its instructions to summarize and discuss the saved answers. This is a normal chat, not plan mode."
	a.say("Opening a discussion with %s...", r.Host)
	if err := a.interactive(r.Host, chatArgs(r.Host, r.Dir, seed), r.Workspace); err != nil {
		return fmt.Errorf("discussion ended with an error: %w; reopen with chorus resume %s", err, r.ID)
	}
	return nil
}
func (a *App) install() error {
	source, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".local", "bin")
	filename := "chorus"
	if runtime.GOOS == "windows" {
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			return fmt.Errorf("LOCALAPPDATA is unavailable")
		}
		dir = filepath.Join(base, "Chorus", "bin")
		filename += ".exe"
	}
	dest := filepath.Join(dir, filename)
	if same, _ := filepath.Abs(source); same == dest {
		a.say("Already installed: %s", dest)
		return nil
	}
	if err = os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	b, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	// Refuse to replace an existing program accidentally; upgrades are explicit copies.
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return fmt.Errorf("could not install at %s (if upgrading, replace that file explicitly): %w", dest, err)
	}
	_, err = f.Write(b)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	a.say("Installed: %s", dest)
	a.say("Add %s to your user PATH if needed, open a new terminal, then run chorus setup.", dir)
	return nil
}
