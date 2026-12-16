package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as three tiny CLI programs on every OS. This exercises
// real subprocesses, argv boundaries, filesystem writes and timeouts, not mocks
// of the implementation's internal functions.
func TestMain(m *testing.M) {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if os.Getenv("CHORUS_TEST_HELPER") == "1" && validAgent(name) {
		os.Exit(fakeAgent(name))
	}
	os.Exit(m.Run())
}
func fakeAgent(name string) int {
	dir := os.Getenv("CHORUS_TEST_CAPTURE")
	args := os.Args[1:]
	joined := strings.Join(args, " ")
	_ = write(filepath.Join(dir, name+".invoked"), "yes")
	login := strings.Contains(joined, "login") && !strings.Contains(joined, "status")
	if strings.Contains(joined, "status") {
		if os.Getenv("CHORUS_TEST_EXPIRED") == name {
			if _, err := os.Stat(filepath.Join(dir, name+".login")); err != nil {
				return 1
			}
		}
		return 0
	}
	if login {
		if os.Getenv("CHORUS_TEST_LOGIN_GRANDCHILD") == "1" {
			// The real CLI behind a wrapper: it keeps working until stopped.
			for i := 0; i < 300; i++ {
				_ = write(filepath.Join(dir, name+".heartbeat"), strconv.Itoa(i))
				time.Sleep(100 * time.Millisecond)
			}
			return 0
		}
		if os.Getenv("CHORUS_TEST_LOGIN_CHILD") == name {
			return fakeLoginWrapper()
		}
		if os.Getenv("CHORUS_TEST_LOGIN_FAIL") == name {
			return 1
		}
		if os.Getenv("CHORUS_TEST_SLEEP") == name {
			time.Sleep(30 * time.Second)
		}
		_ = write(filepath.Join(dir, name+".login"), "signed in")
		return 0
	}
	cwd, _ := os.Getwd()
	stdinText := ""
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeNamedPipe != 0 {
		if sb, err := io.ReadAll(os.Stdin); err == nil {
			stdinText = string(sb)
		}
	}
	b, _ := json.Marshal(map[string]any{"args": args, "stdin": stdinText, "cwd": cwd, "start": time.Now().UnixNano()})
	f, _ := os.OpenFile(filepath.Join(dir, name+".calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	fmt.Fprintln(f, string(b))
	f.Close()
	if os.Getenv("CHORUS_TEST_SLEEP") == name {
		time.Sleep(30 * time.Second)
	}
	if os.Getenv("CHORUS_TEST_FAIL") == name {
		fmt.Fprintln(os.Stderr, "service unavailable")
		return 7
	}
	if os.Getenv("CHORUS_TEST_EXPIRED") == name {
		if _, err := os.Stat(filepath.Join(dir, name+".login")); err != nil {
			fmt.Fprintln(os.Stderr, "Please sign in")
			return 1
		}
	}
	time.Sleep(200 * time.Millisecond)
	fmt.Println("Answer from", name)
	return 0
}

// fakeLoginWrapper behaves like the npm Codex launcher: it starts the real CLI
// as a child and forwards SIGINT and SIGTERM to it, but cannot forward SIGKILL.
func fakeLoginWrapper() int {
	child := exec.Command(os.Args[0], os.Args[1:]...)
	child.Env = append(os.Environ(), "CHORUS_TEST_LOGIN_GRANDCHILD=1")
	if err := child.Start(); err != nil {
		return 1
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		for s := range sig {
			_ = child.Process.Signal(s)
		}
	}()
	if err := child.Wait(); err != nil {
		return 1
	}
	return 0
}

func helpers(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin with spaces")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		ext := ""
		if runtime.GOOS == "windows" {
			ext = ".exe"
		}
		src, err := os.Open(self)
		if err != nil {
			t.Fatal(err)
		}
		dst, err := os.OpenFile(filepath.Join(bin, n+ext), os.O_CREATE|os.O_WRONLY, 0700)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(dst, src)
		src.Close()
		dst.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CHORUS_TEST_HELPER", "1")
	// Race-instrumented helper binaries otherwise sleep one second at exit,
	// which is unrelated to the agent timeout behavior under test.
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("CHORUS_TEST_CAPTURE", dir)
	t.Setenv("CHORUS_CONFIG_DIR", filepath.Join(dir, "config"))
	return dir
}
func testRun(t *testing.T, mode string) *Run {
	t.Helper()
	dir := t.TempDir()
	r := &Run{Assistants: names, Dir: dir, ID: filepath.Base(dir), Created: time.Now(), Question: "What about A & B? 'quotes' \"double\" %PATH% $HOME\n第二行", Mode: mode, Host: "agy", Timeout: 3, Results: map[string]Result{}}
	if mode == "project" {
		r.Workspace = t.TempDir()
	}
	if err := workspace(r); err != nil {
		t.Fatal(err)
	}
	if mode == "general" {
		t.Cleanup(func() { os.RemoveAll(r.Workspace) })
	}
	if err := write(filepath.Join(dir, "query.txt"), r.Question); err != nil {
		t.Fatal(err)
	}
	return r
}
func fakeConsole(t *testing.T, a *App, input string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input")
	if err := write(path, input); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(filepath.Join(t.TempDir(), "console"))
	if err != nil {
		t.Fatal(err)
	}
	a.in = in
	a.out = out
	a.reader = bufio.NewReader(in)
	t.Cleanup(a.close)
}
func TestParallelAnswersAndArguments(t *testing.T) {
	capture := helpers(t)
	r := testRun(t, "general")
	a := &App{output: io.Discard}
	if err := a.fanout(context.Background(), r, names); err != nil {
		t.Fatal(err)
	}
	var starts []int64
	for _, n := range names {
		v := r.Results[n]
		if v.Code != 0 || v.Bytes == 0 {
			t.Fatalf("%s: %+v", n, v)
		}
		for _, ext := range []string{".md", ".err", ".status"} {
			if _, err := os.Stat(filepath.Join(r.Dir, n+ext)); err != nil {
				t.Fatal(err)
			}
		}
		var call struct {
			Args  []string
			Cwd   string
			Start int64
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(read(filepath.Join(capture, n+".calls")))), &call); err != nil {
			t.Fatal(err)
		}
		starts = append(starts, call.Start)
		if call.Cwd != r.Workspace {
			t.Fatalf("wrong working directory: %s", call.Cwd)
		}
		if call.Args[len(call.Args)-1] != questionPrompt(r) {
			t.Fatalf("question not passed intact: %q", call.Args)
		}
		for _, arg := range call.Args {
			if arg == "plan" {
				t.Fatal("forced plan mode")
			}
		}
		if n == "claude" {
			if call.Args[2] != "" {
				t.Fatalf("general mode enabled tools: %v", call.Args)
			}
		}
	}
	min, max := starts[0], starts[0]
	for _, v := range starts {
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	if time.Duration(max-min) > 2*time.Second {
		t.Fatal("agents did not start concurrently")
	}
	loaded, err := loadRun(r.Dir)
	if err != nil || loaded.Question != r.Question {
		t.Fatalf("metadata round trip failed: %v", err)
	}
	if !strings.Contains(read(filepath.Join(r.Dir, "synthesis.txt")), "Where the answers agree") {
		t.Fatal("missing friendly synthesis")
	}
}
func TestTimeoutAndFailureIsolation(t *testing.T) {
	helpers(t)
	t.Setenv("CHORUS_TEST_SLEEP", "agy")
	t.Setenv("CHORUS_TEST_FAIL", "codex")
	r := testRun(t, "general")
	r.Timeout = 1
	a := &App{output: io.Discard}
	start := time.Now()
	if err := a.fanout(context.Background(), r, names); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 8*time.Second {
		t.Fatal("timeout did not stop process")
	}
	if r.Results["agy"].Code != 124 || r.Results["codex"].Code != 7 || r.Results["claude"].Code != 0 {
		t.Fatal(r.Results)
	}
}
func TestCancellation(t *testing.T) {
	helpers(t)
	t.Setenv("CHORUS_TEST_SLEEP", "agy")
	r := testRun(t, "general")
	r.Timeout = 0
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	c := runAgent(ctx, r, "agy")
	if c.err != nil || c.result.Code != 130 {
		t.Fatalf("%+v", c)
	}
}
func TestLoginAndSelectiveRetry(t *testing.T) {
	capture := helpers(t)
	t.Setenv("CHORUS_TEST_EXPIRED", "claude")
	r := testRun(t, "general")
	a := &App{output: io.Discard}
	fakeConsole(t, a, "")
	if err := a.fanout(context.Background(), r, names); err != nil {
		t.Fatal(err)
	}
	if r.Results["claude"].State != "Sign-in needed" {
		t.Fatal(r.Results)
	}
	if h := health(context.Background(), "claude"); h.State != "Sign-in needed" {
		t.Fatal(h)
	}
	if err := a.login(context.Background(), "claude", false); err != nil {
		t.Fatal(err)
	}
	options := Options{Command: "retry", Base: filepath.Dir(r.Dir), Args: []string{r.Dir}, NoInteractive: true, Host: "agy", Timeout: 3}
	if err := a.run(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadRun(r.Dir)
	if err != nil || loaded.Results["claude"].Code != 0 {
		t.Fatalf("%v %+v", err, loaded)
	}
	for _, n := range names {
		count := strings.Count(read(filepath.Join(capture, n+".calls")), "\n")
		want := 1
		if n == "claude" {
			want = 2
		}
		if count != want {
			t.Fatalf("%s ran %d times", n, count)
		}
	}
	files, _ := filepath.Glob(filepath.Join(r.Dir, "attempts", "*", "claude", "claude.err"))
	if len(files) != 1 || !strings.Contains(read(files[0]), "Please sign in") {
		t.Fatal("original failed attempt was not retained")
	}
}
func TestInteractiveHostsAndFallback(t *testing.T) {
	for _, host := range names {
		t.Run(host, func(t *testing.T) {
			capture := helpers(t)
			r := testRun(t, "general")
			r.Host = host
			a := &App{output: io.Discard}
			fakeConsole(t, a, "")
			for _, n := range names {
				r.Results[n] = Result{Agent: n, Code: 0, Bytes: 1}
			}
			if err := a.handoff(context.Background(), r); err != nil {
				t.Fatal(err)
			}
			calls := read(filepath.Join(capture, host+".calls"))
			if !strings.Contains(calls, "synthesis.txt") {
				t.Fatal(calls)
			}
			if strings.Contains(calls, "permission-mode") || strings.Contains(calls, "\"plan\"") {
				t.Fatal("plan mode enabled")
			}
		})
	}
	t.Run("fallback", func(t *testing.T) {
		capture := helpers(t)
		t.Setenv("CHORUS_TEST_EXPIRED", "agy")
		r := testRun(t, "general")
		a := &App{output: io.Discard}
		fakeConsole(t, a, "claude\n")
		if err := a.handoff(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		if r.Host != "claude" || read(filepath.Join(capture, "claude.calls")) == "" {
			t.Fatal("fallback host was not used")
		}
	})
}
func TestSetupAndHistory(t *testing.T) {
	helpers(t)
	var out bytes.Buffer
	a := &App{output: &out}
	fakeConsole(t, a, "\n\n\ncodex\n")
	if err := a.setup(context.Background(), Options{Host: "agy"}); err != nil {
		t.Fatal(err)
	}
	if testConfig(t).Host != "codex" {
		t.Fatal("host preference not saved")
	}
	r := testRun(t, "project")
	if err := saveRun(r); err != nil {
		t.Fatal(err)
	}
	if err := a.run(context.Background(), Options{Command: "history", Base: filepath.Dir(r.Dir)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), r.ID) {
		t.Fatal("missing history entry")
	}
}
func TestLegacyAndMissingWorkspace(t *testing.T) {
	d := t.TempDir()
	_ = write(filepath.Join(d, "resume.sh"), "#!/bin/sh")
	_ = write(filepath.Join(d, "query.txt"), "old question")
	_ = write(filepath.Join(d, "mode.txt"), "general")
	_ = write(filepath.Join(d, "workspace.txt"), filepath.Join(d, "gone"))
	_ = write(filepath.Join(d, "claude.status"), "0\n")
	_ = write(filepath.Join(d, "claude.md"), "answer")
	r, err := loadRun(d)
	if err != nil {
		t.Fatal(err)
	}
	if err = workspace(r); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(r.Workspace)
	if strings.Join(r.Assistants, ",") != "claude" || r.Results["claude"].State != "Ready" {
		t.Fatal(r.Results)
	}
	r.Mode = "project"
	r.Workspace = filepath.Join(d, "gone")
	if workspace(r) == nil {
		t.Fatal("missing project should fail")
	}
}
func TestParsingAndModes(t *testing.T) {
	helpers(t)
	for _, args := range [][]string{{"--mode", "bad", "q"}, {"--timeout", "-1", "q"}, {"--host", "bad"}, {"--base-dir"}, {"--wat"}} {
		if _, err := parse(args); err == nil {
			t.Fatal(args)
		}
	}
	o, err := parse([]string{"resume", "latest", "--host", "claude"})
	if err != nil || !o.HostSet || o.Host != "claude" {
		t.Fatal(o, err)
	}
	o, err = parse([]string{"--", "--literal"})
	if err != nil || o.Args[0] != "--literal" {
		t.Fatal(o, err)
	}
	r := testRun(t, "project")
	if !strings.Contains(questionPrompt(r), "project inspection") {
		t.Fatal("wrong project prompt")
	}
	if printArgs("claude", "project", "q", r.Dir, 5)[2] != "Read,Glob,Grep" {
		t.Fatal("wrong project tools")
	}
	if authFailure("normal progress") {
		t.Fatal("progress was mistaken for auth failure")
	}
}

func TestPipedQuestionAndReconnectedHandoff(t *testing.T) {
	helpers(t)
	old := os.Stdin
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	question := "First line with 'quotes'\nSecond line & literal $text"
	if _, err = writer.WriteString(question); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	os.Stdin = reader
	t.Cleanup(func() { os.Stdin = old; reader.Close() })
	a := &App{output: io.Discard}
	fakeConsole(t, a, "")
	base := t.TempDir()
	o := Options{Mode: "general", Host: "agy", Base: base, Timeout: 3, Args: []string{"-"}}
	if err = a.ask(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	runs, err := listRuns(base)
	if err != nil || len(runs) != 1 {
		t.Fatal(runs, err)
	}
	t.Cleanup(func() { os.RemoveAll(runs[0].Workspace) })
	if runs[0].Question != question {
		t.Fatalf("piped question damaged: %q", runs[0].Question)
	}
}
func TestMissingAssistantRetainsOtherAnswers(t *testing.T) {
	helpers(t)
	path, err := exec.LookPath("agy")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(path))
	r := testRun(t, "general")
	a := &App{output: io.Discard}
	if err = a.fanout(context.Background(), r, names); err != nil {
		t.Fatal(err)
	}
	if r.Results["agy"].Code != 127 || r.Results["claude"].Code != 0 || r.Results["codex"].Code != 0 {
		t.Fatal(r.Results)
	}
}

func TestHelpAndQuickstart(t *testing.T) {
	if os.Getenv("CHORUS_TEST_ENTRY") == "1" {
		os.Args = os.Args[2:]
		os.Exit(entry())
	}
	t.Setenv("CHORUS_TEST_ENTRY", "1")
	t.Setenv("CHORUS_CONFIG_DIR", t.TempDir())
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	for _, tc := range []struct {
		args string
		want string
		code int
	}{
		{"help", usage, 0}, {"--help", usage, 0}, {"-h", usage, 0},
		{"quickstart", quickStart, 0}, {"quickstart --help", usage, 0},
		{"quickstart --version", "Chorus " + version + "\n", 0},
		{"help --version", "Chorus " + version + "\n", 0},
		{"help foo", "Chorus: help does not accept positional arguments\n", 2},
		{"help foo bar", "Chorus: help does not accept positional arguments\n", 2},
		{"quickstart foo", "Chorus: quickstart does not accept positional arguments\n", 2},
	} {
		t.Run(tc.args, func(t *testing.T) {
			args := append([]string{"-test.run=^TestHelpAndQuickstart$", "--"}, strings.Fields(tc.args)...)
			cmd := exec.Command(os.Args[0], args...)
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code || string(out) != tc.want {
				t.Fatalf("unexpected exit or output (%v): %q", err, out)
			}
		})
	}
	for _, word := range []string{"help", "quickstart"} {
		o, err := parse([]string{"ask", word})
		if err != nil || o.Command != "ask" || len(o.Args) != 1 || o.Args[0] != word {
			t.Fatal(o, err)
		}
	}
}

func TestAssistantSelection(t *testing.T) {
	capture := helpers(t)
	ctx := context.Background()
	setup := func(input string) error {
		a := &App{output: io.Discard}
		fakeConsole(t, a, input)
		return a.setup(ctx, Options{Host: testConfig(t).Host})
	}
	if err := setup("n\ny\nn\n"); err != nil {
		t.Fatal(err)
	}
	if c := testConfig(t); c.Host != "codex" || strings.Join(c.Enabled, ",") != "codex" {
		t.Fatal(c)
	}
	if _, err := parse([]string{"--host", "agy", "q"}); err == nil {
		t.Fatal("disabled host accepted")
	}
	if err := setup("\n\n\n"); err != nil {
		t.Fatal(err)
	}
	if err := setup("n\nn\nn\n"); err == nil {
		t.Fatal("empty selection accepted")
	}
	a := &App{output: io.Discard}
	if err := a.run(ctx, Options{Command: "doctor"}); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	t.Setenv("CHORUS_TEST_FAIL", "codex")
	if err := a.ask(ctx, Options{Base: base, Mode: "general", Host: "codex", Args: []string{"question"}, NoInteractive: true}); err != nil {
		t.Fatal(err)
	}
	r, err := findRun(base, "latest")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(r.Workspace)
	if len(r.Results) != 1 || r.Results["codex"].Code != 7 {
		t.Fatal(r.Results)
	}
	for _, n := range []string{"agy", "claude"} {
		if size(filepath.Join(capture, n+".invoked")) != 0 || strings.Contains(seedPrompt(r), n+".md") {
			t.Fatalf("disabled %s included", n)
		}
	}
	if err := setup("y\nn\nn\n"); err != nil {
		t.Fatal(err)
	}
	if err := a.run(ctx, Options{Command: "retry", Base: base, NoInteractive: true, Host: "claude"}); err != nil {
		t.Fatal(err)
	}
	if size(filepath.Join(capture, "claude.calls")) != 0 || strings.Count(read(filepath.Join(capture, "codex.calls")), "\n") != 1 {
		t.Fatal("retry changed the original recipients")
	}
}

func testConfig(t *testing.T) Config {
	t.Helper()
	cfg, err := readConfig()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestBrokenPreferencesBlockDispatchButAllowRepair(t *testing.T) {
	helpers(t)
	if err := os.MkdirAll(filepath.Dir(configFile()), 0700); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"enabled":[`, `{"enabled":[]}`, `{"enabled":null}`, `{"enabled":["typo"]}`, `{"enabled":["claude","typo"]}`, `{}`, `{"host":"agy","enable":["agy"]}`} {
		if err := write(configFile(), raw); err != nil {
			t.Fatal(err)
		}
		for _, cmd := range []string{"ask", "retry", "resume", "doctor"} {
			if _, err := parse([]string{cmd}); err == nil {
				t.Fatalf("%s accepted %s", cmd, raw)
			}
		}
	}
	o, err := parse([]string{"setup"})
	if err != nil {
		t.Fatal(err)
	}
	a := &App{output: io.Discard}
	fakeConsole(t, a, "\ny\n\n")
	if err = a.run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if c := testConfig(t); strings.Join(c.Enabled, ",") != "codex" {
		t.Fatal(c)
	}
	if err = write(configFile(), `{"host":"claude"}`); err != nil {
		t.Fatal(err)
	}
	if c := testConfig(t); len(c.Enabled) != 3 || c.Host != "claude" {
		t.Fatal(c)
	}
}

func TestSetupCanSelectDisabledHost(t *testing.T) {
	helpers(t)
	if err := saveJSON(configFile(), Config{Host: "codex", Enabled: []string{"codex"}}); err != nil {
		t.Fatal(err)
	}
	o, err := parse([]string{"setup", "--host", "claude"})
	if err != nil {
		t.Fatal(err)
	}
	a := &App{output: io.Discard}
	fakeConsole(t, a, "\n\n\n\n")
	if err = a.run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if c := testConfig(t); c.Host != "claude" || len(c.Enabled) != 2 {
		t.Fatal(c)
	}
}

func TestSavedChatCannotReachNewAssistant(t *testing.T) {
	capture := helpers(t)
	r := testRun(t, "general")
	r.Assistants = []string{"codex"}
	r.Host = "codex"
	r.Results["codex"] = Result{Agent: "codex", Bytes: 10}
	if err := saveRun(r); err != nil {
		t.Fatal(err)
	}
	if err := saveJSON(configFile(), Config{Host: "claude", Enabled: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	a := &App{output: io.Discard}
	fakeConsole(t, a, "\n")
	for _, cmd := range []string{"retry", "resume"} {
		for _, explicit := range []bool{false, true} {
			o := Options{Command: cmd, Args: []string{r.Dir}, Host: "claude", HostSet: explicit}
			if err := a.run(context.Background(), o); err == nil {
				t.Fatal("unexpected handoff", cmd)
			}
		}
	}
	if err := saveJSON(configFile(), Config{Host: "claude", Enabled: []string{"claude", "codex"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.run(context.Background(), Options{Command: "resume", Args: []string{r.Dir}, Host: "claude"}); err != nil {
		t.Fatal(err)
	}
	if size(filepath.Join(capture, "claude.invoked")) != 0 || size(filepath.Join(capture, "codex.calls")) == 0 {
		t.Fatal("wrong host")
	}
}

func TestCorruptHistoryNeverDispatches(t *testing.T) {
	capture := helpers(t)
	base := t.TempDir()
	older := testRun(t, "general")
	older.Created = time.Now().Add(-time.Hour)
	older.Dir = filepath.Join(base, "older")
	if err := os.Mkdir(older.Dir, 0700); err != nil { // saves never create a question folder
		t.Fatal(err)
	}
	if err := saveRun(older); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "latest-broken")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"query.txt", "codex.status"} {
		if err := write(filepath.Join(dir, file), "0"); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{output: io.Discard}
	fakeConsole(t, a, "\n")
	for _, raw := range []string{"absent", `{"mode":"general"}`, `{"mode":"general","assistants":null}`, `{"mode":"general","assistants":[]}`, `{"mode":"general","assistants":["codex","unknown"]}`, `{"mode":"general","assistants":["agy","agy"]}`, "{"} {
		if raw != "absent" {
			if err := write(filepath.Join(dir, "run.json"), raw); err != nil {
				t.Fatal(err)
			}
		}
		for _, cmd := range []string{"resume", "retry"} {
			for _, id := range []string{dir, "latest"} {
				if err := a.run(context.Background(), Options{Command: cmd, Args: []string{id}, Base: base, Host: "agy"}); err == nil {
					t.Fatalf("%s %s accepted %s", cmd, id, raw)
				}
			}
		}
	}
	for _, n := range names {
		if size(filepath.Join(capture, n+".invoked")) > 0 {
			t.Fatalf("contacted %s", n)
		}
	}
	if _, err := findRun(base, "older"); err != nil {
		t.Fatal(err)
	}
}

func TestBareLaunchErrorWaitsForEnter(t *testing.T) {
	helpers(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	o := Options{Command: "ui", Bare: true, Port: busy.Addr().(*net.TCPAddr).Port, NoOpen: true, Base: t.TempDir(), Timeout: 3, Mode: "general", Host: "agy"}
	a := &App{output: io.Discard}
	fakeConsole(t, a, "\n")
	if err := a.run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "could not start local UI server") {
		t.Fatalf("expected port-in-use error, got %v", err)
	}
	a.holdOnError(o)
	if got := read(a.out.Name()); !strings.Contains(got, "Press Enter to close.") {
		t.Fatalf("bare launch did not wait: %q", got)
	}

	plain := &App{output: io.Discard}
	fakeConsole(t, plain, "\n")
	o.Bare = false
	plain.holdOnError(o)
	if got := read(plain.out.Name()); got != "" {
		t.Fatalf("explicit chorus ui must exit without waiting: %q", got)
	}
}

// A double-clicked window is usually closed rather than stopped with Ctrl+C.
// Windows reports a closed console as SIGTERM; macOS Terminal sends SIGHUP.
func TestStopSignalsShutDownCleanly(t *testing.T) {
	if os.Getenv("CHORUS_TEST_SIGNAL_ENTRY") == "1" {
		os.Args = os.Args[2:]
		os.Exit(entry())
	}
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signals cannot be sent to a child process on Windows")
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Setenv("CHORUS_TEST_SIGNAL_ENTRY", "1")
			t.Setenv("CHORUS_CONFIG_DIR", t.TempDir())
			t.Setenv("GORACE", "atexit_sleep_ms=0")
			cmd := exec.Command(os.Args[0], "-test.run=^TestStopSignalsShutDownCleanly$", "--", "ui", "--no-open", "--port", "0", "--base-dir", t.TempDir())
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			sc := bufio.NewScanner(out)
			for sc.Scan() && !strings.Contains(sc.Text(), "Press Ctrl+C") {
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			var rest []string
			for sc.Scan() {
				rest = append(rest, sc.Text())
			}
			_ = cmd.Wait()
			if code := cmd.ProcessState.ExitCode(); code != 0 || !strings.Contains(strings.Join(rest, "\n"), "Chorus stopped.") {
				t.Fatalf("%s: exit %d, output %q", sig, code, rest)
			}
		})
	}
}

// savedRun creates a saved question directly inside base, as the CLI and UI do.
func savedRun(t *testing.T, base, mode string) *Run {
	t.Helper()
	r := testRun(t, mode)
	dir := filepath.Join(base, r.ID)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	r.Dir = dir
	if err := write(filepath.Join(dir, "query.txt"), r.Question); err != nil {
		t.Fatal(err)
	}
	if err := saveRun(r); err != nil {
		t.Fatal(err)
	}
	return r
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestDeleteRunRemovesQuestionAndTempWorkspace(t *testing.T) {
	base := t.TempDir()
	r := savedRun(t, base, "general")
	if !exists(r.Workspace) {
		t.Fatal("test setup: no temp workspace")
	}
	if err := deleteRun(base, r.ID); err != nil {
		t.Fatal(err)
	}
	if exists(r.Dir) || exists(r.Workspace) {
		t.Fatalf("left behind: dir %t, workspace %t", exists(r.Dir), exists(r.Workspace))
	}
	if runs, err := listRuns(base); err != nil || len(runs) != 0 {
		t.Fatalf("history still lists %d: %v", len(runs), err)
	}
	if err := deleteRun(base, r.ID); !errors.Is(err, errRunNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDeleteRunKeepsProjectWorkspace(t *testing.T) {
	base := t.TempDir()
	r := savedRun(t, base, "project")
	keep := filepath.Join(r.Workspace, "main.go")
	if err := write(keep, "package main"); err != nil {
		t.Fatal(err)
	}
	if err := deleteRun(base, r.ID); err != nil {
		t.Fatal(err)
	}
	if exists(r.Dir) || !exists(keep) {
		t.Fatalf("dir gone %t, project file kept %t", !exists(r.Dir), exists(keep))
	}
}

func TestDeleteRunRejectsUnsafeIDs(t *testing.T) {
	parent := t.TempDir()
	base := filepath.Join(parent, "runs")
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(parent, "x")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(base, ".deleting-x")
	if err := os.Mkdir(hidden, 0700); err != nil {
		t.Fatal(err)
	}
	r := savedRun(t, base, "general")
	for _, id := range []string{"", ".", "..", "../x", ".deleting-x", outside, "a/b", `a\b`} {
		if err := deleteRun(base, id); err == nil {
			t.Fatalf("%q was accepted", id)
		}
	}
	if !exists(outside) || !exists(hidden) || !exists(r.Dir) {
		t.Fatalf("something was deleted: outside %t hidden %t run %t", exists(outside), exists(hidden), exists(r.Dir))
	}
}

func TestDeleteRunRenameFailureKeepsEverything(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs Unix directory permissions as a normal user")
	}
	base := t.TempDir()
	r := savedRun(t, base, "general")
	if err := os.Chmod(base, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(base, 0700) })
	if err := deleteRun(base, r.ID); !errors.Is(err, errRunLocked) {
		t.Fatalf("got %v", err)
	}
	if runs, _ := listRuns(base); len(runs) != 1 || !exists(r.Workspace) {
		t.Fatalf("question or workspace lost after failed rename (%d listed)", len(runs))
	}
}

func TestDeletedLeftoversHiddenAndCleaned(t *testing.T) {
	base := t.TempDir()
	left := filepath.Join(base, ".deleting-old")
	if err := os.Mkdir(left, 0700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"query.txt", "run.json"} {
		if err := write(filepath.Join(left, f), "{}"); err != nil {
			t.Fatal(err)
		}
	}
	if runs, err := listRuns(base); err != nil || len(runs) != 0 {
		t.Fatalf("leftover listed in history: %d %v", len(runs), err)
	}
	cleanupDeleted(base)
	if exists(left) {
		t.Fatal("leftover not cleaned up")
	}
}

func TestDeleteDamagedRun(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "damaged")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := write(filepath.Join(dir, "query.txt"), "q"); err != nil {
		t.Fatal(err)
	}
	if err := deleteRun(base, "damaged"); err != nil || exists(dir) {
		t.Fatalf("damaged question not deleted: %v", err)
	}
}

func TestDeleteCommand(t *testing.T) {
	helpers(t)
	base := t.TempDir()
	r := savedRun(t, base, "general")
	run := func(input string, o Options) (string, error) {
		var out bytes.Buffer
		a := &App{output: &out}
		fakeConsole(t, a, input)
		o.Command, o.Base, o.Host, o.Mode = "delete", base, "agy", "general"
		err := a.run(context.Background(), o)
		return out.String(), err
	}

	if out, err := run("n\n", Options{Args: []string{r.ID}}); err != nil || !strings.Contains(out, "Kept.") || !exists(r.Dir) {
		t.Fatalf("answering n: %q %v (exists %t)", out, err, exists(r.Dir))
	}
	if _, err := run("y\n", Options{Args: []string{r.ID}, NoInteractive: true}); err == nil || !strings.Contains(err.Error(), "needs confirmation") || !exists(r.Dir) {
		t.Fatalf("--no-interactive: %v (exists %t)", err, exists(r.Dir))
	}
	elsewhere := savedRun(t, t.TempDir(), "general")
	if _, err := run("y\n", Options{Args: []string{elsewhere.Dir}}); err == nil || !strings.Contains(err.Error(), "only deletes questions in") || !exists(elsewhere.Dir) {
		t.Fatalf("a path outside the storage folder must be refused: %v", err)
	}
	if out, err := run("y\n", Options{Args: []string{"latest"}}); err != nil || !strings.Contains(out, "Deleted.") || exists(r.Dir) {
		t.Fatalf("answering y: %q %v (exists %t)", out, err, exists(r.Dir))
	}
	if _, err := run("y\n", Options{}); err == nil {
		t.Fatal("delete without an ID must fail")
	}

	if _, err := parse([]string{"delete", "a", "b"}); err == nil {
		t.Fatal("two IDs accepted")
	}
	if o, err := parse([]string{"delete", "latest"}); err != nil || o.Command != "delete" || o.Bare {
		t.Fatalf("%+v %v", o, err)
	}
}

func TestRenameCommand(t *testing.T) {
	helpers(t)
	base := t.TempDir()
	r := savedRun(t, base, "general")
	origQuestion := r.Question

	run := func(cmd string, args ...string) (string, error) {
		var out bytes.Buffer
		a := &App{output: &out}
		err := a.run(context.Background(), Options{Command: cmd, Args: args, Base: base, Host: "agy", Mode: "general"})
		return out.String(), err
	}

	if o, err := parse([]string{"rename", "latest", "My", "Chat"}); err != nil || o.Command != "rename" || len(o.Args) != 3 {
		t.Fatalf("parse rename: %+v %v", o, err)
	}
	if _, err := run("rename", r.ID); err == nil {
		t.Fatal("rename without title must fail")
	}
	elsewhere := savedRun(t, t.TempDir(), "general")
	if _, err := run("rename", elsewhere.Dir, "Sneaky"); err == nil || !strings.Contains(err.Error(), "only renames questions in") {
		t.Fatalf("outside path must be refused: %v", err)
	}

	if out, err := run("rename", "latest", "Reading", "habit"); err != nil || !strings.Contains(out, "Renamed to: Reading habit") {
		t.Fatalf("rename latest: %q %v", out, err)
	}
	if out, err := run("history"); err != nil || !strings.Contains(out, "Reading habit") {
		t.Fatalf("history did not display custom title: %q %v", out, err)
	}
	loaded, err := loadRun(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Title != "Reading habit" || loaded.Question != origQuestion {
		t.Fatalf("loaded run mismatch: title=%q question=%q", loaded.Title, loaded.Question)
	}

	// Delete confirmation preview should display the custom title.
	var delOut bytes.Buffer
	a := &App{output: &delOut}
	fakeConsole(t, a, "n\n")
	if err := a.run(context.Background(), Options{Command: "delete", Args: []string{r.ID}, Base: base, Host: "agy", Mode: "general"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(delOut.String(), "Reading habit") {
		t.Fatalf("delete confirmation did not show custom title: %q", delOut.String())
	}

	// Resetting with empty title restores original prompt display.
	if out, err := run("rename", r.ID, ""); err != nil || !strings.Contains(out, "Title reset.") {
		t.Fatalf("reset title: %q %v", out, err)
	}
	wantCollapsed := strings.Join(strings.Fields(origQuestion), " ")
	if out, err := run("history"); err != nil || !strings.Contains(out, wantCollapsed) {
		t.Fatalf("history after reset: %q %v", out, err)
	}
}

func TestLargePromptOverflowHandling(t *testing.T) {
	capture := helpers(t)
	origGOOS := argvPromptGOOS
	argvPromptGOOS = "windows"
	t.Cleanup(func() { argvPromptGOOS = origGOOS })

	if !promptFitsArgv("windows", strings.Repeat("a", maxWindowsPromptUTF16)) {
		t.Fatal("exact Windows limit should fit inline")
	}
	if promptFitsArgv("windows", strings.Repeat("a", maxWindowsPromptUTF16+1)) {
		t.Fatal("over Windows limit should overflow")
	}
	if promptFitsArgv("windows", strings.Repeat(`"`, maxWindowsPromptUTF16/2+1)) {
		t.Fatal("Windows quote escaping margin should trigger overflow")
	}
	if promptFitsArgv("linux", strings.Repeat("a", maxUnixPromptBytes+1)) {
		t.Fatal("over Unix limit should overflow")
	}

	r := testRun(t, "general")
	r.Question = "BEGIN-" + strings.Repeat("context ", 3200) + "-END"
	fullPrompt := questionPrompt(r)
	if promptFitsArgv("windows", fullPrompt) {
		t.Fatalf("test prompt should exceed Windows inline budget (len=%d)", len(fullPrompt))
	}

	for _, n := range names {
		c := runAgent(context.Background(), r, n)
		if c.err != nil || c.result.Code != 0 {
			t.Fatalf("%s failed: err=%v result=%+v", n, c.err, c.result)
		}
		var call struct {
			Args  []string
			Stdin string
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(read(filepath.Join(capture, n+".calls")))), &call); err != nil {
			t.Fatal(err)
		}
		switch n {
		case "claude":
			if call.Stdin != fullPrompt {
				t.Fatalf("claude did not receive full prompt on stdin (got %d bytes, want %d)", len(call.Stdin), len(fullPrompt))
			}
			for _, a := range call.Args {
				if strings.Contains(a, "BEGIN-") {
					t.Fatalf("claude overflow prompt leaked into argv: %v", call.Args)
				}
			}
		case "codex":
			if len(call.Args) == 0 || call.Args[len(call.Args)-1] != "-" {
				t.Fatalf("codex overflow should pass '-' arg, got %v", call.Args)
			}
			if call.Stdin != fullPrompt {
				t.Fatalf("codex did not receive full prompt on stdin (got %d bytes, want %d)", len(call.Stdin), len(fullPrompt))
			}
		case "agy":
			promptPath := filepath.Join(r.Dir, "agy-prompt.txt")
			if got := read(promptPath); got != fullPrompt {
				t.Fatalf("agy-prompt.txt mismatch (got %d bytes, want %d)", len(got), len(fullPrompt))
			}
			joined := strings.Join(call.Args, " ")
			if !strings.Contains(joined, "--add-dir "+r.Dir) || !strings.Contains(joined, promptPath) {
				t.Fatalf("agy overflow args missing --add-dir or prompt path: %v", call.Args)
			}
		}
	}
}

// Antivirus or indexing can briefly lock a file on Windows; removal retries.
func TestDeleteRunRetriesRemoval(t *testing.T) {
	base := t.TempDir()
	r := savedRun(t, base, "general")
	calls := 0
	orig := removeAll
	removeAll = func(p string) error {
		if strings.HasPrefix(filepath.Base(p), deletingPrefix) {
			calls++
			if calls < 3 {
				return errors.New("file in use")
			}
		}
		return orig(p)
	}
	t.Cleanup(func() { removeAll = orig })
	if err := deleteRun(base, r.ID); err != nil {
		t.Fatal(err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(base, deletingPrefix+"*")); len(leftovers) != 0 || calls < 3 {
		t.Fatalf("leftovers %v after %d attempts", leftovers, calls)
	}
}

// A save from work that was already running must not recreate a question
// that was deleted meanwhile.
func TestSavesNeverRecreateDeletedQuestion(t *testing.T) {
	base := t.TempDir()
	r := savedRun(t, base, "general")
	if err := write(filepath.Join(r.Dir, "claude.md"), "answer"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(r.Dir); err != nil {
		t.Fatal(err)
	}
	if err := saveRun(r); !errors.Is(err, errRunNotFound) || exists(r.Dir) {
		t.Fatalf("saveRun: %v, folder back %t", err, exists(r.Dir))
	}
	if err := saveDiscussion(r.Dir, nil); !errors.Is(err, errRunNotFound) || exists(r.Dir) {
		t.Fatalf("saveDiscussion: %v, folder back %t", err, exists(r.Dir))
	}
	if err := archiveAttempt(r, "claude"); err == nil || exists(r.Dir) {
		t.Fatalf("archiveAttempt: %v, folder back %t", err, exists(r.Dir))
	}
}

func generalRunJSON(workspace string) string {
	return fmt.Sprintf(`{"id":"x","mode":"general","host":"agy","workspace":%q,"results":{}}`, workspace)
}

// Leftovers and damaged questions still lose their temp working folder; a
// project folder is never touched.
func TestDeleteRemovesWorkspaceOfLeftoversAndDamagedRuns(t *testing.T) {
	base := t.TempDir()
	tempWS := func() string {
		d, err := os.MkdirTemp("", "chorus-general-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
		return d
	}
	leftWS, damagedWS, project := tempWS(), tempWS(), t.TempDir()

	left := filepath.Join(base, ".deleting-old")
	if err := os.Mkdir(left, 0700); err != nil {
		t.Fatal(err)
	}
	if err := write(filepath.Join(left, "run.json"), generalRunJSON(leftWS)); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(base, ".deleting-proj")
	if err := os.Mkdir(proj, 0700); err != nil {
		t.Fatal(err)
	}
	if err := write(filepath.Join(proj, "run.json"), fmt.Sprintf(`{"mode":"project","workspace":%q}`, project)); err != nil {
		t.Fatal(err)
	}
	cleanupDeleted(base)
	if exists(left) || exists(leftWS) || exists(proj) || !exists(project) {
		t.Fatalf("leftover %t, its workspace %t, project leftover %t, project kept %t", exists(left), exists(leftWS), exists(proj), exists(project))
	}

	// run.json lacks an assistant list, so the question shows as Unavailable.
	damaged := filepath.Join(base, "damaged")
	if err := os.Mkdir(damaged, 0700); err != nil {
		t.Fatal(err)
	}
	if err := write(filepath.Join(damaged, "run.json"), generalRunJSON(damagedWS)); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRun(damaged); err == nil {
		t.Fatal("test setup: run should be damaged")
	}
	if err := deleteRun(base, "damaged"); err != nil || exists(damaged) || exists(damagedWS) {
		t.Fatalf("damaged delete: %v, folder %t, workspace %t", err, exists(damaged), exists(damagedWS))
	}
}

func TestDeleteLatestDamagedAndExplains(t *testing.T) {
	base := t.TempDir()
	savedRun(t, base, "general")
	time.Sleep(10 * time.Millisecond)
	damaged := filepath.Join(base, "zzz-damaged")
	if err := os.Mkdir(damaged, 0700); err != nil {
		t.Fatal(err)
	}
	if err := write(filepath.Join(damaged, "query.txt"), "q"); err != nil {
		t.Fatal(err)
	}
	if runs, _ := listRuns(base); len(runs) != 2 || filepath.Base(runs[0].Dir) != "zzz-damaged" {
		t.Fatalf("test setup: newest should be the damaged one: %+v", runs)
	}
	var out bytes.Buffer
	a := &App{output: &out}
	fakeConsole(t, a, "y\n")
	if err := a.run(context.Background(), Options{Command: "delete", Args: []string{"latest"}, Base: base, Host: "agy", Mode: "general"}); err != nil || exists(damaged) {
		t.Fatalf("delete latest: %v (exists %t)", err, exists(damaged))
	}
	if !strings.Contains(out.String(), "kept by the assistants themselves") {
		t.Fatalf("no note about terminal chats: %q", out.String())
	}
}

func TestDeleteCommandDetails(t *testing.T) {
	base := t.TempDir()
	run := func(input string, o Options) (string, error) {
		var out bytes.Buffer
		a := &App{output: &out}
		if input != "" {
			fakeConsole(t, a, input)
		}
		o.Command, o.Base, o.Host, o.Mode = "delete", base, "agy", "general"
		err := a.run(context.Background(), o)
		return out.String(), err
	}

	// A mistyped ID says so, even without a terminal.
	if _, err := run("", Options{Args: []string{"nope"}, NoInteractive: true}); err == nil || !strings.Contains(err.Error(), "no saved question nope") {
		t.Fatalf("missing ID with --no-interactive: %v", err)
	}

	// Without a terminal, the error is about deleting, not resume.
	r := savedRun(t, base, "general")
	orig := openTerminal
	openTerminal = func() (*os.File, *os.File, error) { return nil, nil, errors.New("no console") }
	_, err := run("", Options{Args: []string{r.ID}})
	openTerminal = orig
	if err == nil || strings.Contains(err.Error(), "resume") || !strings.Contains(err.Error(), "delete needs confirmation") || !exists(r.Dir) {
		t.Fatalf("no terminal: %v", err)
	}

	// The folder path Chorus prints after a question works, with or without
	// a trailing separator; a hidden folder in storage does not.
	if out, err := run("y\n", Options{Args: []string{r.Dir + string(filepath.Separator)}}); err != nil || !strings.Contains(out, "Deleted.") || exists(r.Dir) {
		t.Fatalf("saved-answers path: %q %v", out, err)
	}
	hidden := filepath.Join(base, ".deleting-x")
	if err := os.Mkdir(hidden, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := run("y\n", Options{Args: []string{hidden}}); err == nil || !exists(hidden) {
		t.Fatalf("hidden folder path: %v", err)
	}
}
