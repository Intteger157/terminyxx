<div align="center">

<img src="build/appicon.png" alt="Terminyxx" width="128" height="128">

# Terminyxx

**SSH, SFTP and Remote Desktop in one app for Windows and macOS.**

Chat with **Codex CLI** or **Claude Code** alongside your SSH session, or share one terminal with a local **MCP** client.

**[Download Terminyxx](https://github.com/Intteger157/terminyxx/releases/latest)** · [Agent chat and MCP](#agent-chat-and-mcp) · [Features](#features) · [Keyboard shortcuts](#keyboard-shortcuts)

[![CI](https://github.com/Intteger157/terminyxx/actions/workflows/ci.yml/badge.svg)](https://github.com/Intteger157/terminyxx/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Intteger157/terminyxx?include_prereleases&color=7c6af7)](https://github.com/Intteger157/terminyxx/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![Platforms](https://img.shields.io/badge/platforms-Windows%20%7C%20macOS-lightgrey)
![Wails](https://img.shields.io/badge/Wails-v2-red)
![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)

</div>

---

Keep a live log open in one SSH pane, edit the service configuration over SFTP in another, and check a Windows host in an RDP tab. Import your existing connections, save the layout as a workspace and reopen it next time. Terminyxx uses [Wails](https://wails.io) and the system WebView. Agent integrations are optional.

## Agent chat and MCP

When a service fails to start, you can ask **“Read the last 20 lines, explain the first error and suggest a check I can run myself.”** Review the terminal snapshot before sharing it. You can leave command execution off throughout.

| How you work | Where to start | What stays connected |
| --- | --- | --- |
| Chat with **Codex CLI** or **Claude Code** inside Terminyxx | **Agent** in the SSH status bar | Each pane keeps a separate conversation. The panel follows focus while each request stays with its original host. |
| Use your own **Model Context Protocol (MCP)** client | **Settings → MCP** | One SSH pane stays shared even when you switch tabs. Setup examples are included for Codex and Claude Code. |

**By default, each terminal read requires approval and commands are off.** The CLI may send messages and tool results to its provider. Review snapshots for sensitive data even when masking is enabled.

### Start a chat

1. Install and sign in to Codex CLI or Claude Code where it will run. Choose **Local** for this computer or **Remote** for the SSH host.
2. Connect to a regular SSH terminal, select **Agent** in the status bar and choose the provider. Open the gear next to it to choose **Local** or **Remote** and review permissions. Terminyxx remembers both selections for that host. External MCP sharing can stay off.
3. Ask a question. Check the target and the requested lines before approving a read. Use **Copy response** for the full Markdown reply or **Copy code** for a single block.

**Chat history** lists open conversations in this pane and saved chats for the authenticated SSH host. Use **New chat** for a separate context, select a conversation to continue it or use the trash icon to end it. Switching providers, locations or panes keeps existing chats open. Each chat starts a dedicated CLI process on its first message. Idle chats retain context but cannot use terminal tools. Each request has a five-minute timeout.

While a request is running, type a follow-up and press **Enter** or **Queue**. Messages run in order after the current reply. Remove pending items with **×**. **Stop** interrupts the active turn and pauses the queue. After a stop or error, review the pending messages before selecting **Resume**. Unsent messages stay in memory and are discarded when the panel closes, the host disconnects or the app locks.

Click **Context** for token usage or **/ commands** for available actions. Both menus preserve an existing draft. A dash means the CLI has not reported usage yet.

Click **Model** (or the current model name) above the message box to search the selected CLI's models. You can also type `/model` followed by part of a name or ID. Use the arrow keys and Enter to choose, or Esc to close. If discovery fails, enter an explicit model ID. Terminyxx remembers the selected model for each SSH host, separately for Codex and Claude Code in Local and Remote. It applies to subsequent requests, including queued messages, new chats and reopened chats. **Context** and `/status` also show the model reported for the last reply when it differs from the selection. Model availability depends on the CLI and account.

| Command | Action |
| --- | --- |
| `/status`, `/context` | Show agent settings or the token count and window size. |
| `/compact` | Ask the running agent to summarize its context. Earlier messages stay visible in the panel. |
| `/model`, `/model <id>` | Open the model picker or set a model by ID. |
| `/new`, `/history`, `/clear` | Start a separate chat, open the list, or remove the current chat after confirmation. |
| `/help` | Show the available commands. |

**History is enabled by default for new chats.** Use the gear to turn saving off separately for Local and Remote on each host. A chat keeps the setting it had when it started. Closing the panel, locking Terminyxx or disconnecting ends the running processes and clears unsaved drafts and temporary chats. Reconnect as the same user on the same host and select **Chat history** to reopen a saved conversation.

- **Local** stores completed messages in Terminyxx's SQLite database, encrypted with AES-256-GCM. The random key stays in the OS keychain and uses the app vault when a master password is set. If storage fails, the panel warns you and never falls back to plaintext. The CLI runs without native session persistence. On the first request after reopening, the CLI receives up to 48 KiB of recent conversation text. Private CLI state and tool traces are excluded. Removing the chat deletes its stored messages.
- **Remote** uses the CLI's native session on the SSH host. Default data locations are `~/.codex/sessions` and `~/.claude/projects`. The CLI can save unencrypted messages and tool output. SSH protects the connection. Access to files at rest depends on the server. Terminyxx stores only host and chat identifiers, the provider, the remote session ID and an update time on this computer. Deleting a saved remote chat (including `/clear`) requires confirmation and deletes its history over SSH. Codex requires a version supporting `codex delete --force <UUID>`. Claude Code deletion targets only the matching session transcript (`.jsonl`). Terminyxx retains the link if it cannot confirm remote deletion. Closing a panel or deleting an SSH profile never deletes remote transcripts. This does not erase provider records, server backups or separate tool artifacts.

The history view reads recent messages only (up to 1 MiB and 400 messages). Open chats use memory while active. Saved chats and links are excluded from sync. Deleting the SSH profile removes both from this computer. Provider retention, server audit logs, shell history and terminal recordings are separate.

<details>
<summary>CLI discovery, requirements and split panes</summary>

Use a current CLI. Codex needs app-server support for dynamic tools, isolated ephemeral threads and, for saved remote chats, thread resume. Claude Code uses streaming JSON input and output with `--no-session-persistence` for local and temporary chats, and `--session-id` or `--resume` for saved remote chats. Both run in a temporary working directory.

- **Local** (default) checks `PATH` and `~/.local/bin`, common Homebrew paths on macOS, and the CLI bundled with the Codex desktop app on Windows and macOS. Windows needs a native executable. Restart Terminyxx if you changed `PATH`.
- **Remote** uses a separate exec channel on the existing SSH connection. The host needs a POSIX shell and `mktemp`. Claude Code also needs SSH remote port forwarding for a private MCP listener on `127.0.0.1`. Codex routes tool calls over the process channel. Discovery checks the noninteractive SSH `PATH`, `~/.local/bin`, `~/.npm-global/bin`, `/opt/homebrew/bin` and `/usr/local/bin`. Use **Check again** after installing a missing CLI. Terminyxx never switches to a local agent automatically.

Use Remote only on a trusted host. The server receives your messages and, for Claude Code, a session-specific MCP token over SSH. Each open remote chat takes an SSH channel and uses server memory. Close the panel to release idle sessions if the server reaches its channel limit.

Switch panes with Alt+Arrow or a click. Agents can work simultaneously in different panes. Drag the chat's left edge to resize it or double-click to reset the width.

</details>

### Connect an external MCP client

Select a connected SSH pane and open **Settings → MCP** on the same computer as your client.

1. Choose **Generate and copy token**. Save the token securely and supply it to the client through the `TERMINYXX_MCP_TOKEN` environment variable. Only the digest is stored in Terminyxx. Replacing the token invalidates the previous one.
2. Select your client. For **Codex**, merge the snippet into `~/.codex/config.toml`. For **Claude Code**, choose **Copy command** and run it in PowerShell, Bash or Zsh to register Terminyxx for all projects. You can also merge the JSON into `~/.claude.json` manually. Both options reference the environment variable and use the selected port (default `47727`). Keep the token out of configuration files and shell history.
3. Set permissions, choose **Start sharing**, then connect the client. Check the **MCP on** indicator and target before connecting. Anyone with the token on this computer can use the enabled tools while sharing is on. Click the indicator to stop sharing. Disconnecting, locking or quitting revokes the grant. Reconnecting requires a new grant.

<details>
<summary>Permissions, command execution and output limits</summary>

Each provider and location has separate permissions. External MCP sharing also has its own permissions. By default, terminal reads require approval and commands are off. In chat, use the gear next to the agent selector to change permissions. Terminyxx remembers the selection and permissions locally for the SSH profile, address, port, user and verified host key. Quick connections are separate from saved profiles. **Allow all** persists across new chats, reconnects and restarts until you change it or delete the profile. Deleting a profile removes its saved agent settings. Open chats keep their visible messages in memory and reset permissions for subsequent turns. External sharing permissions last only for the current grant.

- **Read terminal** (`read_terminal`) shares recent rendered rows, including scrollback. The default is 50 rows, up to 200 rows and 64 KiB. Choose **Off**, **Ask every time** to preview a snapshot, or **Allow** to share without prompting. Masking recognized secrets is best effort.
- **Run commands** (`run_command`) offers **Off**, **Ask every time** and **Allow all**. With **Allow all**, Terminyxx runs commands without prompting. External clients may still ask for approval. By default a separate SSH channel runs each command with the connected user's privileges in a fresh noninteractive shell. The command can change remote files and returns output even when terminal reads are off. Output is capped at 32 KiB per stream. Closing the channel after cancellation or the 30-second timeout may leave a remote process running.
- **Show commands and output in terminal** is off by default. Enable it under the agent gear or in **Settings → MCP** to display background commands in the shared terminal. The command appears at launch. Captured output, errors and exit status appear when it finishes. Terminyxx masks recognized secrets and marks truncated results. These local lines appear in scrollback without sending the command to the shell again. They are separate from the SSH session recording. While a program uses the alternate screen, display waits until the normal screen returns.
- For interactive programs, ask the agent to run a command such as `htop` in the main terminal. With `interactive: true`, `run_command` sends the line and Enter to the selected terminal. Keep the shell at an empty prompt. Terminyxx blocks input on an alternate screen but cannot detect every running program or unfinished line. The agent gets a dispatch receipt only. Output stays in the terminal and reading it requires **Read terminal**. Use the terminal to exit the program, even after closing the chat.

Only the selected live SSH connection is available. The tools do not expose saved profiles, stored credentials, other panes, SFTP-only sessions, container panes, RDP or serial and Telnet connections.

</details>

**Before enabling commands**, check the target host and SSH user. Commands run with that user's privileges. In chat, **Allow all** persists across restarts. External MCP access ends when you stop sharing, disconnect, lock or quit.

## Features

### Terminal
- **xterm.js terminals** with tabs, **split panes** (right / down), drag-and-drop layout and live theming
- **Restore previous session** on Home reconnects open tabs and restores split layouts. Choose automatic restore or turn off local session storage in Settings → Terminal. The snapshot includes quick connection details and excludes passwords and terminal output.
- Terminal themes, keyword highlighting and a command palette (`Ctrl+Shift+P`) with quick-connect for `user@host:port`
- Auth by password, keyboard-interactive, key files (OpenSSH, **PuTTY `.ppk`**) and **ssh-agent** (including Windows OpenSSH and Pageant)
- Host key verification with a trusted-hosts manager
- **Jump hosts** (ProxyJump chains through saved hosts) and **port forwarding**: local (`-L`), remote (`-R`) and SOCKS5 (`-D`), started with the host or from the status bar
- **Snippets** with `{{placeholders}}`, and **typing in all panes** of a split tab at once
- **Session recording** (asciicast v2, never keystrokes) with playback, seeking and full-text search across all recordings
- Optional server monitor in the status bar: CPU, RAM, disk and network for Linux hosts
- **Containers**: open a shell in a Docker / Podman container or a Kubernetes pod in a new pane
- Quick connections and saved profiles for **Telnet** and **serial ports** (baud, parity, stop bits)

### SFTP
- Dual-pane **Total Commander-style** file manager (F3 / F5 / F6 / F7 / F8, multi-select, drag between panes)
- Recursive, concurrent transfers with progress and cancel; drop files from Explorer / Finder to upload
- Reuses the terminal's SSH connection, so no second login
- **Edit remote files** with `F4`: conflict detection, atomic save, CRLF preserved

### Host library
- Folders, colors, drag-and-drop ordering; SSH and RDP hosts side by side
- Passwords are stored in the **OS keychain** (Windows Credential Manager / macOS Keychain), never in the database
- **Import** from OpenSSH config (including `ProxyJump`), MobaXterm, PuTTY, KiTTY, WinSCP, SecureCRT, Tabby, Termius (CSV), FileZilla and `.rdp` files

### RDP
- Open a **built-in RDP session** in a tab or full screen, with clipboard, file transfer, audio playback, printers and shared folders.
- Share folders read-only or allow writes per host. Read-only shares stay disabled in the system client.
- Choose **Open in system client** to use the native RDP app. It manages its own credentials. The built-in client uses passwords saved in the OS keychain.

### Sync
- **Encrypted sync file**: export hosts, folders and snippets to one file (Argon2id + AES-256-GCM) and import it on another computer, through any cloud folder or git repository

### Security
- **App lock** with an Argon2id master password, auto-lock on inactivity / minimize / sleep, **Windows Hello** and **Touch ID**
- **Hide from screen capture and screen sharing**, with a notice when sharing is detected
- **Output masking** for secrets and tokens in terminal output
- Paste protection, OSC 52 policy, clipboard auto-clear, modern-only SSH algorithms by default
- Strict Content Security Policy in production builds

## Download

Grab the latest build from the [Releases page](https://github.com/Intteger157/terminyxx/releases):

| Platform | File |
| --- | --- |
| Windows x64 | `Terminyxx-<version>-windows-x64-setup.exe` or `-portable.exe` |
| Windows ARM64 | `Terminyxx-<version>-windows-arm64-setup.exe` or `-portable.exe` |
| macOS Intel (12 Monterey or newer) | `Terminyxx-<version>-macos-x64.dmg` or `.zip` |
| macOS Apple Silicon (12 Monterey or newer) | `Terminyxx-<version>-macos-arm64.dmg` or `.zip` |

Every release includes `SHA256SUMS.txt` for verification.

## Keyboard shortcuts

App shortcuts use `Ctrl+Shift`, so plain `Ctrl` keys stay with your shell (on macOS, lock is `Cmd+L`).

| Shortcut | Action |
| --- | --- |
| `Ctrl+Shift+P` | Command palette |
| `Ctrl+Shift+T` / `W` | New connection / close tab |
| `Ctrl+Shift+D` / `E` | Split right / down |
| `Ctrl+Shift+F` | Toggle SFTP panel |
| `Ctrl+Shift+B` | Toggle sidebar |
| `Ctrl+Shift+[` / `]` | Previous / next tab |
| `Ctrl+Shift+L` | Lock the app |
| `Ctrl+Shift+M` | Toggle output masking |
| `Ctrl+Shift+S` | Snippets |
| `Ctrl+Shift+G` | Type in all panes of the tab |
| `F4` (SFTP panel) | Edit the selected server file |
| `Ctrl+,` | Settings |

## Build from source

Requirements: [Go 1.26](https://go.dev/dl/), [Node.js 24](https://nodejs.org/) and the
[Wails CLI](https://wails.io/docs/gettingstarted/installation) v2.

```bash
wails dev      # live development with hot reload
wails build    # production build into build/bin/
```

Run the tests (the SSH/SFTP tests start an in-process server, so nothing external is needed):

```bash
cd frontend && npm ci && node --test tests/*.test.mjs && npm run build && cd ..
go vet ./...
go test ./...
```

Set `TERMINYXX_DATA_DIR=<dir>` to keep the database and `known_hosts` somewhere else while experimenting.

## License

[MIT](LICENSE) © Intteger157
