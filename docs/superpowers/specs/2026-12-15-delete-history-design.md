# Delete saved questions from history

Date: 2026-12-15 · Status: awaiting approval

## Why

Two reasons, both from the user: keep the history list tidy, and privacy (a
deleted question should really be gone from Chorus). Today the only way is
deleting folders by hand.

## Goals

- Delete one saved question from its own page in the browser UI.
- Select several questions in the history list and delete them together.
- `chorus delete ID|latest` on the command line, with the same behavior.
- Deletion is permanent and complete within Chorus: question, answers, retry
  attempts, browser follow-up chat, and the question's temporary working folder.

## Non-goals

- Undo, trash, or archive (keeping data around defeats the privacy goal).
- "Delete older than…" or delete-all.
- Deleting the assistants' own transcripts of terminal follow-up chats (Claude
  Code, Codex, and agy store those themselves; Chorus says so instead).

## Anti-goals

- Never delete anything outside the Chorus storage folder, except a general
  question's own `chorus-general-*` folder inside the system temp folder.
  A project question's workspace is the user's project and is never touched.
- Never leave a half-deleted question showing in history.

## Approaches considered

1. **Rename to a hidden `.deleting-<id>` folder, then remove it (chosen).**
   The rename is a single step: if Windows refuses because a file is open,
   nothing changes and the user gets a clear message. Once renamed, the question
   has left history even if removal is interrupted; leftovers are removed later.
2. Remove the folder directly. Rejected: a locked file midway leaves a partial
   question that history shows as "Unavailable", bad for tidiness and privacy.
3. Trash or recycle bin. Rejected: keeps the data.

## Design

**Deleting a question** (one Go function used by the UI and the command line):
1. Refuse if the folder is not directly inside the storage folder.
2. Refuse if the browser UI has answers or a follow-up still running for it
   ("Stop it first").
3. Read the question's workspace path from `run.json`, if readable.
4. Rename `<id>` to `.deleting-<id>` in the storage folder. On failure:
   "Couldn't delete this question. Close any open files from it and try again."
5. Remove `.deleting-<id>`; errors here are not shown to the user.
6. If the workspace is a `chorus-general-*` folder directly inside the system
   temp folder, remove it.

**Leftovers:** `listRuns` skips hidden (`.`-prefixed) folders, so a renamed
question never shows in history. Starting the UI and running `chorus delete`
both remove any leftover `.deleting-*` folders.

**Damaged questions** (shown as "Unavailable") can be deleted too.

**Browser UI:**
- The open question's page gets a **Delete** button.
- The history list gets a **Select** toggle: checkboxes appear, plus
  **Delete selected (N)** and **Cancel**. Questions with answers still arriving
  can't be selected.
- Confirmation (one question):
  "Delete "QUESTION"? This permanently removes the question, its answers,
  retries and browser follow-up chat from Chorus. It can't be undone. Follow-up
  chats you had in the terminal are kept by the assistants themselves."
- Confirmation (several): "Delete N questions? …" with the same text.
- Several are deleted one request at a time; failures are reported, for example
  "2 of 7 couldn't be deleted: close any open files from them and try again."
- If the open question is deleted, the page returns to a new question.
- API: `DELETE /api/runs/{id}` → 200 `{"deleted": true}`; 409 while running;
  409 with the "close any open files" message when the rename fails; 404 if it
  no longer exists. Same token and origin checks as the other endpoints.

**Command line:** `chorus delete ID|latest`. Shows the question's date and first
line, asks "Delete permanently? [y/N]", then deletes. `--no-interactive` refuses
("delete needs confirmation"). Help text and GUIDE list it.

**Testing:**
- Deleting removes the folder and the general temp workspace, and never a
  project workspace or anything outside storage (including an absolute path or
  `..` given as the ID).
- A running question can't be deleted (409).
- A failed rename deletes nothing (simulated by an unwritable storage folder on
  Unix).
- A leftover `.deleting-*` folder is hidden from history and removed on startup.
- The CLI asks first, deletes on "y", keeps on anything else, and refuses with
  `--no-interactive`.
- The served page contains the Select and Delete controls and the confirmation
  text.

## Calls I made (check these)

- No `--yes` flag for scripted deletion yet; add later if needed.
- Deleted temp workspaces only when they match Chorus's own `chorus-general-*`
  pattern in the system temp folder, to rule out deleting anything else.
- Version becomes 0.5.0 (a new feature).
