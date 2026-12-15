# Double-click UI, Quit, Sign in, Install links — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Bare `chorus` opens the browser UI (so double-click works on Windows and macOS), the UI gains Quit, Sign in, and Install links, and the release becomes 0.4.0.

**Architecture:** `parse` turns an implicit, question-less, interactive `ask` into the `ui` command and marks it `Bare`. `webServer` gains a quit channel that `serveUI` selects on, a per-assistant login tracker that runs the assistant's login attached to Chorus's own console, and install links sent in `/api/state`. `ui.html` renders the new controls. No new dependencies.

**Tech Stack:** Go 1.25+ standard library (toolchain 1.27.5 at `~/.local/go/bin`), `testing`, `net/http/httptest`; vanilla JS in `ui.html`; `node --check` for JS syntax.

**Spec:** `docs/superpowers/specs/2026-12-15-double-click-ui-design.md`

## Global Constraints

- Every command-line path keeps working: `chorus "q"`, piped stdin, `chorus -`, `chorus ask`, `chorus ui`, `login`, `setup`, `doctor`, `history`, `resume`, `retry`, `install`.
- `--no-interactive` or piped stdin never starts a server or opens a browser.
- Never display raw sign-in output; never store credentials.
- Pass prompts and arguments as discrete subprocess arguments; never route through a shell.
- Interactive sign-in attaches to the foreground console and is **not** isolated (`isolate` must not be applied: `Setsid` detaches it from the terminal).
- Preserve build tags in `process_unix.go` / `process_windows.go`.
- Install URLs: Claude Code `https://code.claude.com/docs/en/setup`; Codex `https://developers.openai.com/codex/cli/`; agy has none ("Install agy from your Antigravity distribution.").
- Copy fixed by the spec: Quit confirm "Answers are still arriving. Stop Chorus anyway? Saved answers stay in history and you can retry the rest later."; stopped page "Chorus has stopped. You can close this tab."; terminal "Chorus stopped."; sign-in console line "Signing in to NAME. Follow the steps in your browser; if it asks for a code, type it here."; sign-in UI hint "Follow the steps in your browser. If it asks for a code, look at the Chorus window."
- `VERSION` becomes `0.4.0`.
- Before each commit: `gofmt -l .` prints nothing, `go vet ./...` passes, `go test ./...` passes. After Tasks 3 and 4: `go test -race ./...`.

## Review Focus

1. Quit while a sign-in is running: the login process is killed, the server exits, nothing hangs. → Task 4 `TestWebQuitStopsRunningLogin`.
2. Quit sent twice (two tabs, double click): no panic from closing a channel twice; both get 200. → Task 3 `TestWebQuit`.
3. Bare `chorus` with a corrupt settings file: the UI must still open (it already shows `configError` and lets the user fix it) rather than failing in `parse`. → Task 1 `TestBareLaunchOpensUI`.
4. Bare `chorus` whose UI cannot start (port in use): the error is shown and the window waits for Enter. → Task 2 `TestBareLaunchErrorWaitsForEnter`.
5. Sign in clicked for an assistant that is not installed: a clear 404 with the install hint, not a hung "running" state. → Task 4 `TestWebLogin` case.

---

### Task 0: Branch and land the build.py fix

**Files:** `scripts/build.py` (already edited, uncommitted on `main`), the spec, this plan.

- [ ] **Step 1:** `git switch -c feat/double-click-ui` (carries the uncommitted changes).
- [ ] **Step 2:** Verify with real Go: `PATH=$HOME/.local/go/bin:$PATH python3 scripts/build.py` → six ZIPs, `cd dist && sha256sum -c SHA256SUMS` all OK, `zipinfo` shows `-rwxr-xr-x` for the binary.
- [ ] **Step 3:** Commit `scripts/build.py` alone: "Remove stale package folders and set ZIP file modes explicitly". Commit the spec and plan: "Add design and plan for double-click UI".

### Task 1: Bare `chorus` becomes the UI

**Files:**
- Modify: `main.go` (`Options`, `parse`, `usage`, `quickStart`)
- Test: `web_test.go` (next to `TestParseUICommand`)

**Interfaces:**
- Produces: `Options.Bare bool` (true only when parse converted a bare launch into `ui`); package var `stdinInteractive func() bool` (default: `os.Stdin.Stat()` succeeds and mode has `os.ModeCharDevice`); tests override it.

- [ ] **Step 1: Write the failing test `TestBareLaunchOpensUI`**

```go
func TestBareLaunchOpensUI(t *testing.T) {
	helpers(t)
	old := stdinInteractive
	t.Cleanup(func() { stdinInteractive = old })
	stdinInteractive = func() bool { return true }
	for _, args := range [][]string{{}, {"--port", "0", "--no-open"}} {
		o, err := parse(args)
		if err != nil || o.Command != "ui" || !o.Bare {
			t.Fatalf("%v: %+v %v", args, o, err)
		}
	}
	// A broken settings file must not stop the UI from opening.
	if err := write(configFile(), "{broken"); err != nil {
		t.Fatal(err)
	}
	if o, err := parse(nil); err != nil || o.Command != "ui" {
		t.Fatalf("corrupt config blocked UI: %+v %v", o, err)
	}
	os.Remove(configFile())
	for _, tc := range []struct{ args []string; want string }{
		{[]string{"ask"}, "ask"},
		{[]string{"a question"}, "ask"},
		{[]string{"--no-interactive"}, "ask"},
	} {
		o, err := parse(tc.args)
		if err != nil || o.Command != tc.want || o.Bare {
			t.Fatalf("%v: %+v %v", tc.args, o, err)
		}
	}
	stdinInteractive = func() bool { return false } // piped stdin
	if o, err := parse(nil); err != nil || o.Command != "ask" || o.Bare {
		t.Fatalf("piped: %+v %v", o, err)
	}
}
```

- [ ] **Step 2:** Run `go test -run TestBareLaunchOpensUI .` → FAIL (`stdinInteractive` / `Bare` undefined).

- [ ] **Step 3: Implement in `main.go`.** In `parse`, remember whether `args[0]` was a subcommand. Decide bare-ness **before** the config-error check (so a corrupt config still reaches the UI): after the option loop, if no subcommand was given, `len(o.Args) == 0`, `!o.NoInteractive`, `!o.Help`, `!o.Version`, and `stdinInteractive()`, then `o.Command = "ui"; o.Bare = true`. Update `usage`: replace the bare-`chorus` line with `chorus                            Open the browser UI (same as double-clicking)` and add `chorus ask                        Type a multiline question in the terminal; finish with a dot`; reword the `chorus ui` line to `chorus ui                         Open the browser UI (options: --port, --no-open)`. In `quickStart`, step 2 becomes "Double-click Chorus, or run chorus, to open it in your browser. Or ask from the terminal: chorus "How can I build a reading habit?"".

- [ ] **Step 4:** `go test ./...` → PASS (including `TestHelpAndQuickstart`, which compares against `usage`/`quickStart`).

- [ ] **Step 5: Commit** "Open the browser UI when chorus runs without a question".

### Task 2: Bare-launch errors wait for Enter

**Files:** Modify `main.go` (`runCommand`); Test `chorus_test.go`.

**Interfaces:**
- Consumes: `Options.Bare`.
- Produces: `func (a *App) holdOnError(o Options)`: when `o.Bare`, prints `Press Enter to close.` to the console and reads one line; no-op otherwise or when `openConsole` fails.

- [ ] **Step 1: Write the failing test `TestBareLaunchErrorWaitsForEnter`.** Occupy a port with `net.Listen("tcp", "127.0.0.1:0")`; build `a := &App{output: io.Discard}`, `fakeConsole(t, a, "\n")`; call `a.run(ctx, Options{Command: "ui", Bare: true, Port: busyPort, NoOpen: true, Base: t.TempDir(), Timeout: 3, Mode: "general", Host: "agy"})`, assert it returns an error containing `could not start local UI server`; then call `a.holdOnError(o)` and assert the console output file contains `Press Enter to close.`. Also assert `holdOnError` with `Bare: false` writes nothing.
- [ ] **Step 2:** Run it → FAIL (`holdOnError` undefined).
- [ ] **Step 3:** Implement `holdOnError`; in `runCommand`, after printing `Chorus: <err>` to stderr, call `a.holdOnError(o)` when the error is not `context.Canceled`.
- [ ] **Step 4:** `go test ./...` → PASS.
- [ ] **Step 5: Commit** "Keep a double-clicked window open when Chorus cannot start".

### Task 3: Quit endpoint and shutdown

**Files:** Modify `web.go` (`webServer`, `newWebServer`, `handler`, `serveUI`); Test `web_test.go`.

**Interfaces:**
- Produces: fields `quit chan struct{}` (made in `newWebServer`) and `quitOnce sync.Once`; `func (s *webServer) requestQuit()` (closes `quit` once); `func (s *webServer) handleQuit(w http.ResponseWriter, r *http.Request)` (POST only, else 405; writes `{"stopping": true}` with 200, flushes, then `requestQuit()`); route `mux.HandleFunc("/api/quit", s.withAuth(s.handleQuit))`. `serveUI` adds `case <-ws.quit:` to its `select`, running the same shutdown as `ctx.Done()`, then `a.say("Chorus stopped.")` and returns nil.

- [ ] **Step 1: Write the failing test `TestWebQuit`.** Using `newTestWebServer`: POST `/api/quit` without token → 401; GET with token → 405; POST with token → 200 and `ws.quit` is closed (non-blocking receive succeeds); a second POST → 200, no panic.
- [ ] **Step 2: Write the failing test `TestServeUIQuitExits`.** Run `a.serveUI(ctx, Options{Port: 0, NoOpen: true, Base: t.TempDir(), Timeout: 3})` in a goroutine with `a.output` a `bytes.Buffer` guarded by a mutex (or an `io.Pipe` reader); read the printed URL, extract port and token, POST `/api/quit` with `X-Chorus-Token`, `Host: 127.0.0.1:<port>`; assert `serveUI` returns nil within 5 seconds and output contains `Chorus stopped.`.
- [ ] **Step 3:** Run both → FAIL.
- [ ] **Step 4:** Implement per Interfaces.
- [ ] **Step 5:** `go test ./... && go test -race ./...` → PASS.
- [ ] **Step 6: Commit** "Add a quit endpoint that stops the local UI server".

### Task 4: Sign in from the UI and install links in state

**Files:** Modify `web.go`, `agents.go`; Test `web_test.go`, `chorus_test.go` (`fakeAgent`).

**Interfaces:**
- Produces in `agents.go`: `var installLinks = map[string]string{"claude": "https://code.claude.com/docs/en/setup", "codex": "https://developers.openai.com/codex/cli/"}`; `func runAttached(ctx context.Context, cmd *exec.Cmd, in, out *os.File) error` (sets Stdin/Stdout/Stderr, starts, waits; on `ctx.Done()` calls `cmd.Process.Kill()` — never `killTree`, which on Unix would signal Chorus's own process group — then waits and returns `ctx.Err()`).
- Produces in `web.go`: field `console func() (*os.File, *os.File, error)` (default `console`, overridable in tests); fields `loginMu sync.Mutex`, `logins map[string]string` (values `"running"`, `"done"`, `"failed"`; absent = idle), `loginActive bool`; `func (s *webServer) handleLogin(w, r)` routed at `/api/login/` with `withAuth`; `handleState` adds `"logins": <copy of map>` and `"installLinks": installLinks`.
- `handleLogin` rules, in order: non-POST → 405; name from path not `validAgent` → 400 "Unknown assistant."; `agentCommand(name, loginArgs(name, false)...)` error → 404 with the error text plus " Use the Install link in Settings."; `loginActive` → 409 "Finish the current sign-in first."; `s.console()` error → 409 "Chorus has no terminal window to sign in with. Run chorus login NAME in a terminal." (NAME substituted); else set `running`, `loginActive = true`, `s.wg.Add(1)`, respond 202 `{"login": "running"}`, and in a goroutine: write the console line from Global Constraints to `out`, `runAttached(s.serverCtx, cmd, in, out)`, close the console files, then `health(s.serverCtx, name)`; record `done` if `Ready`, else `failed`; clear `loginActive`; `s.wg.Done()`.

- [ ] **Step 1: Extend `fakeAgent`** login branch: if `CHORUS_TEST_LOGIN_FAIL == name` return 1 without writing `.login`; if `CHORUS_TEST_SLEEP == name` sleep 30 s before writing.
- [ ] **Step 2: Write the failing test `TestWebLogin`** (call `helpers(t)` first; set `CHORUS_TEST_EXPIRED=claude`; set `ws.console` to return temp files like `fakeConsole`). Cases: POST `/api/login/bogus` → 400; GET → 405; console func returns error → 409 containing `chorus login claude`; success → 202, then poll `/api/state` until `logins.claude == "done"` within 8 s and the console file contains `Signing in to claude.`; with `CHORUS_TEST_LOGIN_FAIL=codex` and `CHORUS_TEST_EXPIRED=codex` → ends `failed`; remove `agy` from PATH (as `TestMissingAssistantRetainsOtherAnswers` does) → 404 containing `Install`; state JSON `installLinks.claude == "https://code.claude.com/docs/en/setup"`.
- [ ] **Step 3: Write the failing test `TestWebLoginBusy`**: with `CHORUS_TEST_SLEEP=claude`, first POST `/api/login/claude` → 202, second POST `/api/login/codex` → 409 "Finish the current sign-in first.".
- [ ] **Step 4: Write the failing test `TestWebQuitStopsRunningLogin`**: start a sleeping login as above, then cancel the server context (what `serveUI` does on quit) and assert `ws.wg.Wait()` returns within 5 s and `logins.claude` is `failed`.
- [ ] **Step 5:** Run them → FAIL.
- [ ] **Step 6:** Implement per Interfaces.
- [ ] **Step 7:** `go test ./... && go test -race ./...` → PASS.
- [ ] **Step 8: Commit** "Let the browser UI start assistant sign-in and link to install pages".

### Task 5: UI controls

**Files:** Modify `ui.html`.

**Interfaces:**
- Consumes: `POST /api/quit`; `POST /api/login/{name}`; `/api/state` fields `logins`, `installLinks`; existing `api()`, `refreshState()`, `refreshHealth()`, `renderHealthStrip()`, `renderSettingsBody()`, `esc()`.

- [ ] **Step 1: Quit.** Add `<button class="icon-btn" id="quitBtn" title="Stop Chorus">Quit</button>` after `settingsBtn` (and in `.mobile-bar`). Handler: if any run in `state.meta.runs` has `active` true, `confirm()` with the exact confirm copy; POST `/api/quit`; set a `stopped` flag that makes every polling function return early; replace `document.body.innerHTML` with a centered message using the exact stopped copy. If the POST fails because the server is already gone, show the same page.
- [ ] **Step 2: Sign in.** In `renderSettingsBody` and `renderHealthStrip`, for state `Sign-in needed`: a `Sign in` button (`data-login="NAME"`). While `state.meta.logins[NAME] === 'running'`, replace it with the exact sign-in UI hint. On click: POST `/api/login/NAME`; on non-2xx show the returned message in `#globalError`; on 202 poll `refreshState()` every 2 s until the status is not `running`, then `refreshHealth()`. Keep the existing `chorus login NAME` hint as a smaller fallback line.
- [ ] **Step 3: Install links.** For state `Not installed / unavailable`: if `installLinks[NAME]` exists, `<a href=... target="_blank" rel="noopener">Install</a>`; else for agy the text "Install agy from your Antigravity distribution.".
- [ ] **Step 4: Verify.** Extract the `<script>` body and run `node --check` on it → no output. Then run `go run . ui --no-open --port 0` with `CHORUS_CONFIG_DIR` pointing at a temp dir, and with curl (token from the printed URL): GET `/` contains `id="quitBtn"`; `/api/state` has `logins` and `installLinks`; POST `/api/quit` → 200 and the process exits printing `Chorus stopped.`.
- [ ] **Step 5: Commit** "Add Quit, Sign in, and Install controls to the browser UI".

### Task 6: Docs and version

**Files:** `VERSION`, `README.md`, `GUIDE.md`.

- [ ] **Step 1:** `VERSION` → `0.4.0`.
- [ ] **Step 2:** README quick start: lead with "Double-click `chorus.exe` (Windows) or `chorus` (macOS) to open Chorus in your browser"; command table: `chorus` = open the browser UI, add `chorus ask` = type a question in the terminal; keep `chorus "question"` example.
- [ ] **Step 3:** GUIDE: new "First run" subsection — Windows SmartScreen "More info → Run anyway"; macOS right-click → Open (or `xattr -d com.apple.quarantine chorus`); keep the window open while using Chorus; Quit button stops it. Update the `chorus ui` section (bare `chorus` does the same; Quit; Sign in button runs the assistant's own sign-in in the Chorus window; Install links). Update anywhere it says bare `chorus` prompts for a question.
- [ ] **Step 4:** `go test ./...` (the version and usage tests read these) and `PATH=$HOME/.local/go/bin:$PATH python3 scripts/build.py` → six `chorus-0.4.0-*.zip`, and the 0.3.0 ZIPs and folders are removed; `dist/chorus-0.4.0-linux-x64/chorus --version` → `Chorus 0.4.0`.
- [ ] **Step 5: Commit** "Release 0.4.0: document double-click UI, Quit, and sign-in".

### Task 7: Final verification

- [ ] `gofmt -l .` empty; `go vet ./...`; `go test -race ./...`; `go test -run TestCorruptHistoryNeverDispatches ./...` → all pass.
- [ ] Cross-compile check: `GOOS=windows go build -o /dev/null .` and `GOOS=darwin go build -o /dev/null .` succeed.
- [ ] Push the branch and confirm the Linux, macOS, and Windows jobs plus packaging pass in GitHub Actions before opening the PR (PR body: user-visible change, example `chorus` / `chorus ask` invocations, verification steps).
