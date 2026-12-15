# Double-click opens the UI, with Quit, Sign in, and Install links

Date: 2026-12-15 · Status: awaiting approval

## Why

Chorus is being handed to non-technical people on Windows and macOS as a ZIP.
Today, double-clicking the executable starts the terminal question prompt, and
the browser UI is reachable only by typing `chorus ui`. Sign-in also requires
typing `chorus login NAME`. The goal is a release someone can use end to end
without typing a command, while keeping the full command line for people who
want it.

## Goals

- Double-clicking `chorus.exe` (Windows) or `chorus` (macOS Finder) opens the
  browser UI.
- The UI has a Quit button that stops Chorus cleanly.
- The UI can start each assistant's own sign-in, and notices when it finishes.
- The UI links to official install pages for assistants that are missing.
- Every existing command-line path keeps working.

## Non-goals

- Installing assistant CLIs for the user.
- Signing, notarizing, or a `Chorus.app` bundle.
- Reading, storing, or showing credentials or raw sign-in output.
- Detecting a "double-click" specifically; the rule is about bare `chorus`.

## Anti-goals

- Breaking scripts: piped questions (`echo q | chorus`) and
  `chorus --no-interactive` must not start a server or open a browser.
- A UI that keeps running invisibly with no way to stop it.

## Approaches considered

1. **Bare `chorus` opens the UI on every platform (chosen).** One rule works for
   Windows double-click, macOS Finder (which runs the binary in Terminal exactly
   like typing `chorus`), and Linux file managers. Cost: bare `chorus` in a
   terminal changes meaning; the old prompt moves to `chorus ask`.
2. Windows console-ownership detection plus a macOS `Open Chorus.command`
   launcher. Rejected: two files on Mac, the launcher is also quarantined by
   Gatekeeper, and behavior differs per platform.
3. A macOS `Chorus.app`. Rejected for now: packaging work, and unsigned apps are
   treated more harshly by Gatekeeper without a paid Apple Developer account.

For sign-in, running the CLI login headless and relaying its output to the
browser was rejected: Claude's login can ask for pasted input, and the project
never displays raw auth output. Opening a new Terminal window on macOS was
rejected because it triggers an automation permission prompt.

## Design

### 1. Command dispatch

`chorus` with **no subcommand and no question** opens the UI when all hold:

- stdin is a terminal or a character device such as `/dev/null` (not a pipe or
  file), and
- `--no-interactive` is not set.

Otherwise behavior is unchanged: a piped question is asked; `--no-interactive`
with no question still errors "provide a question or pipe one into Chorus".

- `chorus "question"` → asks in the terminal, unchanged.
- `chorus ask` with no question → the existing terminal prompt (welcome,
  optional first-time setup, multi-line question ending with `.`).
- `chorus ui` → unchanged, still accepts `--port` and `--no-open`.
- Bare `chorus` accepts the same `--port`, `--no-open`, `--base-dir`, and
  `--timeout` options as `chorus ui`.
- `help`, `quickstart`, and README/GUIDE describe `chorus` (no arguments) as
  "open the browser UI" and `chorus ask` as the terminal prompt.

### 2. Quit

- New endpoint `POST /api/quit`, behind the existing host, origin, and token
  checks. It replies `200` first, then cancels the server context, which runs the
  existing shutdown path (cancel jobs, `Shutdown`, wait for workers).
- A **Quit** button in the UI header. If any job is still running, it asks
  "Answers are still arriving. Stop Chorus anyway? Saved answers stay in
  history and you can retry the rest later." before calling quit.
- After quit, the page replaces itself with "Chorus has stopped. You can close
  this tab." and stops polling.
- The terminal prints "Chorus stopped." The process exits 0. On Windows, a
  console window opened by double-click then closes on its own; on macOS,
  Terminal shows its normal "Process completed".
- Ctrl+C keeps working as before.

### 3. Sign in from the UI

- New endpoint `POST /api/login/{name}` (same auth). It runs the assistant's
  existing login command (`loginArgs(name, false)`) attached to Chorus's own
  console via `console()`, the same way `chorus login` does today.
- Before starting, the terminal prints a line such as
  "Signing in to claude. Follow the steps in your browser; if it asks for a
  code, type it here."
- Responses:
  - `202` started.
  - `409` if another sign-in is already running ("Finish the current sign-in
    first").
  - `409` if Chorus has no console (for example, started from a Linux file
    manager); the message tells the user to run `chorus login NAME` in a
    terminal.
  - `400` for an unknown name; `404`-style message if the assistant is not
    installed.
- Sign-in state (`idle`, `running`, `done`, `failed`) per assistant is exposed
  in `/api/state` so the UI can show progress. When the login command exits,
  Chorus runs the existing `health` check and records the result.
- UI: a **Sign in** button beside any assistant whose state is "Sign-in needed",
  in the Settings dialog and on the health strip. While running it shows
  "Follow the steps in your browser. If it asks for a code, look at the Chorus
  window." The UI polls state until the sign-in ends and then refreshes health,
  so the badge turns to Ready without pressing "Check sign-in".
- The existing hint text about `chorus login NAME` remains as a fallback line.

### 4. Install links

- When an assistant's state is "Not installed / unavailable", the Settings row
  and health strip show an **Install** link (new tab, `rel="noopener"`):
  - Claude Code: <https://code.claude.com/docs/en/setup>
  - Codex: <https://developers.openai.com/codex/cli/>
  - agy: no public URL; show "Install agy from your Antigravity distribution."
- These URLs already appear in `GUIDE.md`; keep one list in Go and send it to the
  UI through the existing metadata, so the two cannot drift.

### 5. Testing

- `parse`/dispatch tests: bare `chorus` → UI; piped stdin → ask;
  `--no-interactive` with no question → error; `chorus ask` → prompt path;
  bare `chorus --port 0 --no-open` reaches the UI.
- `web_test.go`: quit requires token and origin, returns 200, and the server
  stops; login rejects bad names, reports busy, reports no-console, and records
  done/failed using the fake assistant processes in `chorus_test.go`.
- `go test -race ./...` because quit and login add concurrency.

## Calls made in writing this up (check these)

- If bare `chorus` cannot start the UI (for example, an invalid settings file),
  it prints the error and waits for Enter before exiting, so a double-clicked
  Windows window does not vanish before the error can be read. `chorus ui`
  keeps exiting immediately.
- GUIDE.md gets a short first-run section for each platform: Windows
  SmartScreen "More info → Run anyway", and for the unsigned macOS binary
  System Settings → Privacy & Security → Open Anyway (right-click → Open no
  longer bypasses Gatekeeper since macOS 15).
- Sign-in always uses the browser flow (`device` false); `chorus login --device`
  stays the command-line route for machines without a browser.

## Left to the builder

- Exact button styling and placement within the existing header and modal.
- How the console is shared between the server's own messages and a running
  login (only one login at a time; server messages may interleave).
- Whether to bump `VERSION` to 0.4.0 in this change or at release time
  (recommendation: bump here, since bare `chorus` changes meaning).
