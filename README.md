# Chorus

Ask any combination of Claude, Codex, and agy one question. Chorus saves their answers and opens a chat where you can compare them and ask follow-ups. Allows user to use subscriptions instead of costly APIs.

## Quick start

Extract the [package for your computer](GUIDE.md#first-time-setup), then double-click `chorus.exe` (Windows) or `chorus` (macOS). Chorus opens in your web browser, where you can ask a question, compare answers, sign in to assistants, and press **Quit** when you’re done. Keep the Chorus window open while you use it. The first time, Windows or macOS may warn about an unsigned download: see [First run](GUIDE.md#first-run-on-windows-and-macos).

Each assistant needs its own CLI and account. Settings shows which are missing, with an **Install** link, and a **Sign in** button for any that need it.

Prefer the terminal? Open one in that folder. Setup checks what’s installed, offers sign-in, and lets you choose who hosts the chat.

**Windows PowerShell**

```powershell
.\chorus.exe setup
.\chorus.exe "How can I build a reading habit?"
```

**macOS and Linux**

```sh
chmod +x chorus
./chorus setup
./chorus "How can I build a reading habit?"
```

Once the chat opens, try asking “Which suggestion would be easiest to start today?”

Run `chorus setup` anytime to turn assistants on or off. Enter keeps each setting. Choose at least one assistant. If you choose just one, it hosts the chat automatically.

## Everyday commands

Run `./chorus install` or `.\chorus.exe install` and follow the PATH instructions to use `chorus` from any folder.

| Command | What it does |
| --- | --- |
| `chorus` | Open Chorus in your browser (same as double-clicking) |
| `chorus ask` | Type a question in the terminal; finish with a dot on its own line |
| `chorus help` | List commands and options |
| `chorus quickstart` | Show the first steps again |
| `chorus doctor` | Check who’s signed in |
| `chorus login claude` | Reconnect Claude, or substitute `codex` or `agy` |
| `chorus retry` | Ask only the assistants that missed the last question |
| `chorus history` | List saved questions |
| `chorus rename ID "Title"` | Rename a saved chat (or click **Rename** in the browser; use `""` to reset) |
| `chorus delete ID` | Permanently delete a saved question (or **Delete** / **Select** in the browser) |
| `chorus resume` | Start a fresh chat about the latest saved answers |
| `chorus ui --port 8787` | Open the browser UI on a fixed port (add `--no-open` to only print the address) |

General questions are the default. For code questions, run `chorus --mode project "Explain this project"` from your project folder.

[Full guide](GUIDE.md) · [Assistant installation](GUIDE.md#assistant-installation-and-sign-in) · [Saved questions and recovery](GUIDE.md#saved-questions-and-recovery)
