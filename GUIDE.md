# Chorus user guide

Ask your choice of Claude, Codex, and agy the same question, then discuss their answers with one
of them. General questions are the default. The discussion starts as a normal
chat, without forcing plan mode.

Chorus is one executable. Double-click it, or run `chorus` with nothing after it,
to use it in your web browser; every feature is also available from the
terminal. It does not include the assistants or their subscriptions. You need each assistant's CLI
installed and signed in. Available assistants can still answer if one is missing.

## First-time setup

1. Extract the archive for your operating system and processor.
2. Double-click `chorus.exe` (Windows) or `chorus` (macOS). Chorus opens in your
   browser; open **Settings** to choose assistants, sign in, or find install links.
3. Or, from a terminal in the extracted folder, run the executable's `setup`
   command and follow its prompts.

| Computer | Archive suffix | Run setup |
| --- | --- | --- |
| Windows x64 (Intel/AMD) | `windows-x64.zip` | `.\chorus.exe setup` |
| Windows Arm64 | `windows-arm64.zip` | `.\chorus.exe setup` |
| Linux x64 (Intel/AMD) | `linux-x64.zip` | `./chorus setup` |
| Linux Arm64 | `linux-arm64.zip` | `./chorus setup` |
| Mac with Apple silicon | `macos-arm64.zip` | `./chorus setup` |
| Mac with Intel | `macos-x64.zip` | `./chorus setup` |

On Linux/macOS, run `chmod +x chorus` if your archive extractor did not preserve
executable permissions.

For convenient access from any folder, run `./chorus install` (Windows:
`.\chorus.exe install`). This copies Chorus to `~/.local/bin`, or
`%LOCALAPPDATA%\Chorus\bin` on Windows, and tells you which folder to add to your
user `PATH`. It does not alter shell profiles or system settings. Open a new
terminal after changing PATH. Installation refuses to overwrite an existing
executable; upgrade by replacing that file explicitly. Prefer the new binary
if you also have an older `~/bin/chorus` script on PATH.

### First run on Windows and macOS

- **Windows:** if SmartScreen says it protected your PC, choose **More info**, then
  **Run anyway**. A console window opens next to your browser; leave it open while
  you use Chorus.
- **macOS:** the first time, double-click `chorus` and close the warning. Then
  open **System Settings → Privacy & Security**, scroll to Security, choose
  **Open Anyway** next to Chorus, and confirm. In a terminal,
  `xattr -d com.apple.quarantine chorus` does the same. Terminal opens next to
  your browser; leave it open while you use Chorus.
- Press **Quit** in the browser when you're done. Chorus stops and its window
  closes (macOS Terminal shows "Process completed"). Closing the window also
  stops Chorus cleanly.
- If Chorus cannot start, the window shows why and waits for Enter.

These initial builds are **unsigned** and macOS builds are **not notarized**.
Windows or macOS may warn when opening a downloaded executable. Do not treat the
provided checksums as publisher identity verification; they detect file damage.
Code signing and notarization need the publisher's signing accounts and are not
part of the current local build. Do not disable operating-system security globally.

## Assistant installation and sign-in

Run `chorus setup` to toggle each assistant with y or n. Enter keeps its current
setting. All three start enabled. Choose at least one. Only enabled assistants
receive new questions, appear as host options, or get checked by `doctor`.
A single assistant automatically hosts the chat. Saved answers remain available
when you disable an assistant. A retry only contacts assistants originally asked
that are still enabled and have a missing or failed answer. The same original
recipient restriction applies to discussion hosts on resume and retry, including
fallbacks and explicit host choices. If none remain enabled, use `chorus setup`
to re-enable an original assistant.

If saved settings are unreadable or contain an invalid assistant list, Chorus
stops before sending questions. Run `chorus setup` to repair them. During repair
all assistants start off. Use `chorus setup --host claude` to preselect Claude
as enabled and make it the suggested host. You can change the selection before saving.

In the browser, **Settings** shows each assistant's status. **Sign in** runs that
assistant's own sign-in in the Chorus window: follow the steps in your browser,
and if it asks for a code, type it in the Chorus window. The status turns to
Ready on its own. If you give up partway, choose **Cancel** to stop that
sign-in and try again. Missing assistants show an **Install** link to their official
page. For a machine without a browser, use `chorus login codex --device` or
`chorus login agy --device` in a terminal.

`chorus setup` checks installation and sign-in, offers each official login flow,
and saves your preferred discussion host. It displays installation guidance for
missing assistants; it does **not** download/install third-party CLIs silently.

- Claude Code: <https://code.claude.com/docs/en/setup>
- Codex: <https://developers.openai.com/codex/cli/>
- agy: install the CLI from your Antigravity distribution and ensure `agy` is on
  PATH. Availability and platform support depend on that distribution. Chorus
  cannot provide an assistant that is unavailable for your OS or account.

Chorus itself needs no Bash, Python, Node.js, GNU timeout, or `setsid` command.
An assistant installed through npm still needs Node.js; individual assistants
may have other platform requirements. On Windows, native executables and the
standard Claude/Codex npm shims are supported. Unknown `.cmd`/`.bat` wrappers are
rejected instead of passing questions through a command shell. Linux executables
belong inside WSL; Windows executables use native Windows CLI installations.

```text
chorus doctor
chorus login claude
chorus login codex
chorus login agy
```

For remote/browserless sign-in, use `chorus login codex --device` or
`chorus login agy --device`. Claude uses its own normal login instructions.
Chorus stores **no passwords, API keys, or login tokens**. Each official CLI owns
its credentials. A login-status check is not a guarantee of quota or model access.

Before an interactive consultation, Chorus offers to reconnect assistants whose
login status reports sign-in is needed. If sign-in expires during a question, it
can reconnect and retry just that failed answer. Successful answers remain saved.
Generic network/quota failures are not automatically treated as login failures.

## Ask and discuss

```text
chorus "How can I build a consistent reading habit?"
chorus --host claude "Compare two approaches to learning a language."
chorus --mode project "Review this project's architecture."
chorus --timeout 180 "Compare SQLite and PostgreSQL for a hobby app."
```

Run `chorus ask` for a friendly multiline question prompt. Finish with a dot
on a line by itself. First launch offers setup. (`chorus` alone opens the browser
UI.) Alternatively pipe a question in:

```sh
printf '%s\n' 'How can I read more consistently?' | chorus
```

PowerShell:

```powershell
'How can I read more consistently?' | .\chorus.exe
```

The interactive discussion reconnects to the terminal after reading piped input.
Use `chorus ask "setup"` to ask about a word that is also a command. Options work
before or after the question; `--` ends option parsing.

General mode uses a separate empty folder and asks for plain-language answers.
It avoids the caller's repository context, but personal/global agent settings
can still apply. Project mode retains the current folder for read-only inspection.
Claude has no tools during general fan-out and Read/Glob/Grep during project
fan-out; Codex uses its read-only sandbox; agy uses its sandbox. These are CLI
controls, not an OS security boundary for hooks, plugins, remote tools or agent
session writes. The prompt requests analysis only, with no external actions.

Progress shows startup, arriving answers and a waiting update every ten seconds.
For agy, a local submission acknowledgement is shown when its log reports it;
this depends on agy's log format and is not proof of remote model progress.
The default timeout is **120 seconds per answer**, with `--timeout 0` for no
limit. Timed-out background process trees are terminated. The final interactive
chat has no time limit. Ctrl-C during fan-out cancels workers and retains files.
On Linux/macOS, workers get a separate session so agy's terminal probes cannot
stop a background run. The interactive host inherits the normal terminal.

If the chosen host failed or is not signed in, Chorus offers another signed-in
host. It never silently changes your preferred host for future discussions.

## Local browser UI

```text
chorus
chorus ui
chorus ui --port 8787
chorus ui --port 8787 --no-open
```

`chorus` with no question (or a double-click) does the same as `chorus ui`.
A piped question or `--no-interactive` never opens the browser.

`chorus ui` starts a loopback-only local HTTP server (`127.0.0.1`) protected by
a random per-session token and opens Chorus in your web browser. It lets you
compose questions in General or Project mode, watch answers arrive side by side
or in tabs with rendered Markdown, retry missing answers, browse and rename
saved chats (via **Rename** or double-clicking the chat title), toggle
assistants and host settings, and synthesize or ask follow-up questions
directly in the browser (saved in each run's `discussion.json`).

Keep the window that started Chorus open while you use the browser. **Quit**
stops Chorus; if answers are still arriving it asks first, and anything already
saved stays in history so you can retry the rest later. Ctrl+C in the window
also stops it. The address includes a new token each time, so a bookmark from
an earlier session will not work.

Only one copy of the browser UI runs for each storage folder. Double-clicking
Chorus (or running `chorus ui`) again while it is running just opens the running
copy in your browser. To find it, Chorus keeps its address in `.chorus-ui.json`
in the storage folder while it runs; the file is readable only by you and is
removed when Chorus stops. Avoid running `chorus retry` or `chorus resume` in a
terminal on a question the browser is working on at the same time.

If you run Chorus on a remote Linux machine over SSH, start it with a fixed
port and `--no-open`, forward that port from your local computer (for example
`ssh -L 8787:127.0.0.1:8787 host`), and open the printed URL in your local
browser. You can still reopen any saved run in the terminal with
`chorus resume RUN_ID`.

## Saved questions and recovery

```text
chorus history
chorus resume
chorus resume RUN_ID --host codex
chorus retry
chorus retry RUN_ID --timeout 180
chorus rename RUN_ID "Custom title"
chorus rename latest ""
chorus delete RUN_ID
chorus delete latest
chorus --no-interactive "A question to save for later"
```

`resume` opens a fresh discussion seeded with saved answers; it does **not**
restore the exact transcript of your previous follow-up chat. That transcript
belongs to the host CLI. `retry` asks only assistants with failed or empty answers.
Before overwriting their current answer files, it archives the previous attempt.
No answers are deleted unless you delete them. `--no-interactive` disables login/recovery
prompts and chat handoff, so it also works in CI or without a terminal.

### Deleting saved questions

In the browser, open a question and choose **Delete**, or choose **Select** above
the history list, tick several questions, and choose **Delete selected**. In a
terminal, `chorus delete RUN_ID` (or `latest`, or the "Saved answers:" folder path
Chorus printed) shows the question and asks before deleting; it refuses with
`--no-interactive`. It only deletes questions inside your Chorus storage folder.

Deleting is permanent and can't be undone. It removes the question, every
answer, retried attempts, the browser follow-up chat, and the question's working
folder in the system temp directory. A project question's folder is your
project, so it is never touched. Follow-up chats you had in the terminal
(`chorus resume`, or the chat after a question) are stored by Claude Code, Codex,
or agy themselves; delete those in that tool if you need to.

A question with answers still arriving can't be deleted until you choose
**Cancel** on it or the answers finish. If Chorus is open in your browser,
`chorus delete` goes through it so the same check applies. If a file from the
question is open in another program, Windows may refuse; nothing is deleted, and
the questions stay selected so you can close the file and try again.
Unavailable questions can be deleted too, including with `chorus delete latest`.

If history marks a discussion unavailable, Chorus cannot verify its saved data.
Retry and resume stop before contacting assistants. You can still read the
saved text files directly or open another discussion by ID. Restore the original
`run.json` from backup if available. Early Go runs without an assistant list
also require a verified list before reopening. For Bash runs without JSON,
Chorus requires a regular `resume.sh` file and uses only assistants with valid
status files. It never executes the script.

Each run contains:

- `query.txt`, plus `claude.md`, `codex.md`, and `agy.md`.
- Each assistant's `.err` diagnostic log and `.status` exit code; `agy.log` adds
  agy's internal startup details. Diagnostic output may include routine progress.
- `run.json`, `summary.txt`, and `synthesis.txt` for reopening and diagnosis.
- `attempts/` when an answer was retried.

Default storage is your OS's user cache directory under `chorus/runs`. Existing
`~/.cache/multi-consult` storage is reused when present, and old Bash-created runs
are readable without executing their `resume.sh` scripts. Set `CHORUS_DIR`, the
legacy `MULTI_CONSULT_DIR`, or `--base-dir` to choose a different location.
Use the same base directory for history/resume/retry. An absolute run path works
too. Use a non-cache location if your system automatically clears cache folders.

Preferences live in the OS's user config directory under `chorus/config.json`;
`CHORUS_CONFIG_DIR` overrides that folder. Preferences include enabled assistants and the preferred host.
General-mode working folders are kept under the system temp directory until you
delete the question. If the OS removes one, resume recreates it. Run files contain your questions and answers;
Unix file permissions restrict them to your account. Windows uses inherited ACLs.

Batch completion returns 0 even if an individual assistant failed; inspect
`run.json` or `.status` files for per-agent outcomes. Usage errors return 2,
other command errors return 1, and a cancelled fan-out returns 130.

## Build and verify

Development requires Go 1.25 or newer. Release packaging also uses Python 3;
neither is required to run the executable. There are no external Go dependencies.

```sh
go test ./...
go vet ./...
go build -o chorus .
python3 scripts/build.py
```

Update the root `VERSION` file once per release. The executable, filenames and CI artifact use that version. After a successful build, older Chorus release ZIPs in `dist` are removed.

`scripts/build.py` produces six ZIP archives and `dist/SHA256SUMS` without CGO.
Set `GO=/path/to/go` to choose a toolchain. The GitHub Actions workflow runs native
subprocess tests on Linux, macOS and Windows before packaging artifacts. It does
not publish releases or upload account credentials. The tests use fake assistants
and never consume model credits or access real accounts.

Locally cross-compiling a Windows/macOS binary is not the same as running it on
that OS. Real assistant integration must also be verified on each target OS;
platform-specific assistant availability, sandbox and login behavior may differ.

The old implementation is preserved in `scripts/chorus-legacy.sh` for reference.
