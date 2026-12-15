# Delete Saved Questions Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Permanently delete saved questions from the browser UI (one, or several selected) and from `chorus delete ID|latest`; release 0.5.0.

**Architecture:** One storage function, `deleteRun`, validates the ID, renames the question's folder to a hidden `.deleting-<id>`, removes it, then removes the question's own `chorus-general-*` temp workspace. `listRuns` skips hidden folders; `cleanupDeleted` removes leftovers at UI start and on `chorus delete`. The web server exposes `DELETE /api/runs/{id}` and blocks running questions; the CLI confirms y/N on the console; `ui.html` adds a Delete button and a Select mode.

**Tech Stack:** Go 1.25+ standard library (toolchain at `~/.local/go/bin`), `testing`, `httptest`; vanilla JS in `ui.html`; `node --check`.

**Spec:** `docs/superpowers/specs/2026-12-15-delete-history-design.md`

## Global Constraints

- Delete nothing outside the storage folder, except a workspace that is a direct child of `os.TempDir()` named `chorus-general-*`. Never a project workspace.
- IDs: reject empty, `.`, `..`, anything starting with `.`, and anything containing `/` or `\`. The CLI also accepts `latest`; it rejects paths.
- Fixed copy:
  - rename failure: `Couldn't delete this question. Close any open files from it and try again.`
  - running: `Answers are still arriving for this question. Stop it first.`
  - CLI with `--no-interactive`: `delete needs confirmation; run it in a terminal`
  - UI confirm (one): `Delete "QUESTION"? This permanently removes the question, its answers, retries and browser follow-up chat from Chorus. It can't be undone. Follow-up chats you had in the terminal are kept by the assistants themselves.`
  - UI confirm (several): `Delete N questions? This permanently removes …` (same text after the first sentence).
  - CLI prompt: `Delete permanently? [y/N] ` (via the existing `App.yes`).
- `VERSION` becomes `0.5.0`.
- Before each commit: `gofmt -l .` empty, `go vet ./...`, `go test ./...`. After Task 2: `go test -race ./...`.

## Review Focus

1. An ID such as `../other`, an absolute path, or `.deleting-x` must never delete anything. → Task 1 `TestDeleteRunRejectsUnsafeIDs`.
2. A project question's workspace (the user's project) survives deletion. → Task 1 `TestDeleteRunKeepsProjectWorkspace`.
3. A rename that fails leaves the question intact and visible. → Task 1 `TestDeleteRunRenameFailureKeepsEverything` (Unix, non-root).
4. Deleting the open question in the UI must not leave the page polling a missing run. → Task 4 (UI returns to the composer; manual check).
5. Deleting while answers are arriving is refused, so a job never writes into a deleted folder. → Task 2 `TestWebDeleteRun` running case.

---

### Task 0: Branch

- [ ] `git switch -c feat/delete-history`; commit the spec and this plan: "Add design and plan for deleting saved questions".

### Task 1: `deleteRun` and leftovers

**Files:** Modify `storage.go`; Test `chorus_test.go`.

**Interfaces (produces):**
- `var errRunNotFound = errors.New("this question no longer exists")`
- `var errRunLocked = errors.New("Couldn't delete this question. Close any open files from it and try again.")`
- `func runDirIn(base, id string) (string, error)`: the ID rules from Global Constraints; returns `filepath.Join(base, id)`. `webServer.safeRunDir` delegates to it.
- `func deleteRun(base, id string) error`: steps 1–6 of the spec's "Deleting a question"; missing folder → `errRunNotFound`; rename error → `errRunLocked`.
- `func cleanupDeleted(base string)`: removes every `.deleting-*` directory in `base`, ignoring errors.
- `listRuns` skips entries whose name starts with `.`.

- [ ] **Step 1: Failing tests** (use `testRun(t, "general")` / `"project"` with `r.Dir` under a temp base: set `base := t.TempDir()` and create the run with `os.Mkdir(filepath.Join(base, id))` + `saveRun`):
  - `TestDeleteRunRemovesQuestionAndTempWorkspace`: after `deleteRun(base, id)`, `r.Dir` and `r.Workspace` are gone; `listRuns(base)` is empty; `deleteRun` again → `errors.Is(err, errRunNotFound)`.
  - `TestDeleteRunKeepsProjectWorkspace`: project run's workspace directory and a file inside it still exist after delete.
  - `TestDeleteRunRejectsUnsafeIDs`: for `""`, `"."`, `".."`, `"../x"`, `".deleting-x"`, an absolute path, `"a/b"`: error, and a sibling folder `x` next to `base` and the run itself still exist.
  - `TestDeleteRunRenameFailureKeepsEverything`: skip on Windows or when `os.Getuid() == 0`; `chmod 0500 base`; `errors.Is(err, errRunLocked)`; run still listed; restore 0700 in cleanup.
  - `TestDeletedLeftoversHiddenAndCleaned`: create `base/.deleting-old/run.json` + `query.txt`; `listRuns` ignores it; `cleanupDeleted(base)` removes it.
  - `TestDeleteDamagedRun`: a folder with only `query.txt` (shown as Unavailable) deletes cleanly.
- [ ] **Step 2:** `go test -run 'TestDeleteRun|TestDeletedLeftovers|TestDeleteDamaged' .` → FAIL (undefined).
- [ ] **Step 3:** Implement. Temp-workspace rule: `filepath.Dir(ws) == filepath.Clean(os.TempDir())` and `strings.HasPrefix(filepath.Base(ws), "chorus-general-")`; compare with `EvalSymlinks` on both sides when possible (macOS `/var` → `/private/var`).
- [ ] **Step 4:** `go test ./...` → PASS. **Step 5:** Commit "Add permanent deletion of saved questions to storage".

### Task 2: `DELETE /api/runs/{id}`

**Files:** Modify `web.go` (`handleRuns`, `serveUI`); Test `web_test.go`.

**Interfaces:** Consumes `deleteRun`, `cleanupDeleted`, `errRunNotFound`, `errRunLocked`. `handleRuns` with one path part: GET → existing; DELETE → `handleDeleteRun(w, id)`; else 405. Active job (`s.jobs[id].active`) → 409 with the running copy; `errRunNotFound` → 404; `errRunLocked` → 409 with its text; success → 200 `{"deleted": true}` and drop `s.jobs[id]`. `serveUI` calls `cleanupDeleted(ws.base)` after the server object exists.

- [ ] **Step 1: Failing test `TestWebDeleteRun`:** create a run via `POST /api/ask` (fake assistants) and wait for it; no token → 401; DELETE → 200 and `/api/state` no longer lists it; DELETE again → 404; `/api/runs/..%2Fx` DELETE → 400; with `CHORUS_TEST_SLEEP=claude` start another ask and DELETE immediately → 409 containing `Stop it first`, then cancel it.
- [ ] **Step 2:** Run → FAIL. **Step 3:** Implement. **Step 4:** `go test ./... && go test -race ./...` → PASS.
- [ ] **Step 5:** Commit "Let the browser UI delete saved questions".

### Task 3: `chorus delete`

**Files:** Modify `main.go` (`parse` command lists, `usage`, `run`); Test `chorus_test.go`.

**Interfaces:** `case "delete"` in `App.run` → `a.deleteCommand(o)`: exactly one argument required (`delete needs a question ID or latest`); `latest` resolves through `findRun(o.Base, "latest")` and `filepath.Base(r.Dir)`; anything with a path separator is rejected by `runDirIn`. `--no-interactive` → error with the fixed copy. Otherwise print `<date>  <first line of question, max 90 runes>` then `a.yes("Delete permanently?")`; on yes → `cleanupDeleted`, `deleteRun`, print `Deleted.`; on no → print `Kept.` and return nil.

- [ ] **Step 1: Failing test `TestDeleteCommand`:** with `fakeConsole(t, a, "n\n")` → run still exists, output contains `Kept.`; with `"y\n"` → gone; `NoInteractive` → error containing `needs confirmation`, run kept; `parse([]string{"delete", "a", "b"})` → error; `parse([]string{"delete", "latest"})` → Command `delete`.
- [ ] **Step 2:** Run → FAIL. **Step 3:** Implement; usage line `chorus delete ID|latest          Permanently delete a saved question`. **Step 4:** `go test ./...` → PASS (`TestHelpAndQuickstart` compares `usage`).
- [ ] **Step 5:** Commit "Add chorus delete".

### Task 4: UI controls

**Files:** Modify `ui.html`; Test `web_test.go`.

- [ ] **Step 1: Failing test `TestIndexHasDeleteControls`:** page contains `id="deleteRunBtn"`, `id="selectHistoryBtn"`, `id="deleteSelectedBtn"`, `method: 'DELETE'`, and the one-question confirm text from Global Constraints (with `${` placeholder for the question).
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3: Implement.**
  - Run page actions: `<button class="danger-btn" id="deleteRunBtn">Delete</button>`, disabled while the job is active (title: the running copy).
  - Sidebar: `Select` toggle (`selectHistoryBtn`) next to the search box. In select mode each history item shows a checkbox (`data-select-id`), active runs are disabled, clicks toggle selection instead of opening, and a bar shows `Delete selected (N)` (`deleteSelectedBtn`, `danger-btn`) and `Cancel`.
  - `deleteRuns(ids)`: one `confirm()` (one vs several copy); `DELETE /api/runs/{id}` one at a time; collect failures; if the open question was deleted, `stopPolling()`, clear selection and `renderComposer()`; `refreshState()`; leave select mode; show `Deleted N questions.` as a toast, or the failure summary `F of N couldn't be deleted: <first error>` via `showError`.
- [ ] **Step 4:** `node --check` on the extracted script → OK; test → PASS. Manual: build, start with `--no-open`, ask a question via API, DELETE via curl, confirm `/api/state` and the folder are gone.
- [ ] **Step 5:** Commit "Add Delete and Select to the browser UI".

### Task 5: Docs, version, final checks

- [ ] `VERSION` → `0.5.0`. README command table: `chorus delete ID` row. GUIDE "Saved questions and recovery": deleting (browser and CLI), what is and isn't removed, permanent.
- [ ] `gofmt -l .`, `go vet` for linux/windows/darwin, `go test -race ./...`, `go test -run TestCorruptHistoryNeverDispatches ./...`, `python3 scripts/build.py` → six `chorus-0.5.0-*.zip`.
- [ ] Commit "Release 0.5.0: delete saved questions"; push; CI green.
