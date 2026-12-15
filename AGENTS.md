# Repository Guidelines

## Project Structure

Chorus is a cross-platform Go CLI in one root package. Start with `main.go` for command parsing, setup, and chat handoff. Use `agents.go` for assistant discovery, authentication checks, and command arguments. Parallel consultations and synthesis prompts live in `consult.go`. Configuration and discussion history live in `storage.go`.

Keep platform-specific process handling in `process_unix.go` and `process_windows.go`. Tests sit beside the source. The original Bash implementation in `scripts/chorus-legacy.sh` serves as a reference.

## Local Development

Run these commands from the repository root with Go 1.25 or newer.

- `go run . help` displays the CLI without sending a question.
- `go build .` builds the local `chorus` or `chorus.exe` executable.
- `go fmt ./...` formats Go files with standard tab indentation.
- `go vet ./...` checks for common Go mistakes.
- `go test ./...` runs the full test suite.

## Coding and Testing

Use descriptive Go names and preserve platform build tags. Pass prompts as discrete subprocess arguments. Keep background assistants isolated from the terminal and attach interactive chats to the foreground console.

Use Go’s `testing` package, `*_test.go` files, and descriptive `TestXxx` functions. Reuse the fake assistant processes in `chorus_test.go` to test login, failures, and timeouts without real accounts. Run `go test -race ./...` after concurrency changes.

For history changes, verify that retry and resume contact only original participants still enabled. Test damaged records with `go test -run TestCorruptHistoryNeverDispatches`.

## Packaging

Update `VERSION` for releases. Run `python3 scripts/build.py` to generate six ZIPs and `dist/SHA256SUMS`. Keep generated files out of Git. Update the short `README.md` and detailed `GUIDE.md` when user-facing behavior changes.

## Commits and Pull Requests

Follow the short imperative subjects in Git history, such as “Block retry and resume when saved assistant history is unverifiable.” Describe the user-visible change, link relevant issues, and list verification steps. For CLI changes, include an example invocation. Check Linux, macOS, Windows, and packaging results in GitHub Actions.
