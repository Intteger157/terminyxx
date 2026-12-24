<div align="center">

<img src="build/appicon.png" alt="Terminyxx" width="128" height="128">

# Terminyxx

**A fast, private SSH terminal, SFTP file manager and RDP launcher for Windows and macOS.**

Tunnels · jump hosts · snippets · session recording · Telnet and serial · encrypted sync

[![CI](https://github.com/Intteger157/terminyxx/actions/workflows/ci.yml/badge.svg)](https://github.com/Intteger157/terminyxx/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Intteger157/terminyxx?include_prereleases&color=7c6af7)](https://github.com/Intteger157/terminyxx/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![Platforms](https://img.shields.io/badge/platforms-Windows%20%7C%20macOS-lightgrey)
![Wails](https://img.shields.io/badge/Wails-v2-red)
![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)

</div>

---

Terminyxx keeps every remote machine you work with in one window: SSH sessions in split panes, a
dual-pane SFTP manager, RDP launching and a host library you can import from the tools you already use.
It is built on [Wails](https://wails.io) (Go backend, native WebView) so it starts instantly, stays
small, and needs no Electron or bundled browser.

## Features

### Terminal
- **xterm.js terminals** with tabs, **split panes** (right / down), drag-and-drop layout and live theming
- **Restore previous session** on Home reconnects open tabs and restores split layouts. Choose automatic restore or turn off local session storage in Settings → Terminal. The snapshot includes quick connection details and excludes passwords and terminal output.
- Terminal themes, keyword highlighting and a command palette (`Ctrl+Shift+P`) with quick-connect for `user@host:port`
- Auth by password, keyboard-interactive, key files (OpenSSH, **PuTTY `.ppk`**) and **ssh-agent** (including the Windows OpenSSH agent)
- Host key verification with a trusted-hosts manager
- **Jump hosts** (ProxyJump chains through saved hosts) and **port forwarding**: local (`-L`), remote (`-R`) and SOCKS5 (`-D`), started with the host or from the status bar
- **Snippets** with `{{placeholders}}`, and **typing in all panes** of a split tab at once
- **Session recording** (asciicast v2, never keystrokes) with playback, seeking and full-text search across all recordings
- Optional server monitor in the status bar: CPU, RAM, disk and network for Linux hosts
- **Containers**: open a shell in a Docker / Podman container or a Kubernetes pod in a new pane
- **Telnet** and **serial ports** (baud, parity, stop bits) next to SSH

### Agent chat and MCP

Open a regular SSH terminal and choose **Agent** in the status bar to chat with a locally installed, signed-in Codex CLI or Claude Code. The CLI may send messages and tool results to its provider. Terminyxx runs each turn in a temporary directory with a private MCP endpoint. The panel keeps recent messages in memory and clears them when you close it, switch terminals, change providers or lock the app. A turn times out after five minutes.

Use a current CLI with noninteractive mode and MCP support. Terminyxx checks PATH and `~/.local/bin`, plus common Homebrew paths on macOS and the bundled Codex executable on Windows and macOS. Windows needs a native executable. Restart Terminyxx after changing PATH.

To use an **external MCP client** on this computer, select the SSH pane to share and open **Settings → MCP**.

1. Choose **Generate and copy token**. Save the token securely and supply it to the client through the `TERMINYXX_MCP_TOKEN` environment variable. Only the digest is stored in Terminyxx. Replacing the token invalidates the previous one.
2. Select Codex or Claude Code and merge the displayed configuration into the client's configuration file. The examples use Streamable HTTP at `http://127.0.0.1:47727/mcp` by default. Keep the token out of configuration files and shell history.
3. Set permissions, choose **Start sharing**, then connect the client. Check the **MCP on** indicator and target before connecting. Anyone with the token on this computer can use the enabled tools while sharing is on. Click the indicator to stop sharing. Disconnecting, locking or quitting revokes the grant. Reconnecting requires a new grant.

The two modes have independent permissions. Both default to asking for terminal reads and disabling commands.

- **Read terminal** (`read_terminal`) shares recent rendered rows, including scrollback. The default is 50 rows, up to 200 rows and 64 KiB. Choose **Off**, **Ask every time** to preview a snapshot, or **Allow** to share without prompting. Masking recognized secrets is best effort.
- **Run commands** (`run_command`) requires approval for each command. A separate SSH channel runs it with the connected user's privileges in a fresh noninteractive shell. The command can change remote files and returns output even when terminal reads are off. Output is capped at 32 KiB per stream. Closing the channel after cancellation or the 30-second timeout may leave a remote process running.

Only the selected live SSH connection is available. The tools do not expose saved profiles, credentials, other panes, SFTP-only sessions, container panes, RDP or serial and Telnet connections.

### SFTP
- Dual-pane **Total Commander-style** file manager (F3 / F5 / F6 / F7 / F8, multi-select, drag between panes)
- Recursive, concurrent transfers with progress and cancel; drop files from Explorer / Finder to upload
- Reuses the terminal's SSH connection, so no second login
- **Edit remote files** with `F4`: conflict detection, atomic save, CRLF preserved

### Host library
- Folders, colors, drag-and-drop ordering; SSH and RDP hosts side by side
- Passwords are stored in the **OS keychain** (Windows Credential Manager / macOS Keychain), never in the database
- **Import** from OpenSSH config, MobaXterm, PuTTY, KiTTY, WinSCP, SecureCRT, Tabby, Termius (CSV), FileZilla and `.rdp` files

### RDP
- One-click launch through the native client (`mstsc` on Windows, the system RDP client on macOS)
- Per-host **redirection**: printers, drives and shared folders, smart cards, COM and USB, audio and microphone, cameras, multiple monitors, RD Gateway
- Saved password kept in the OS keychain and handed to the Windows credential store at launch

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
cd frontend && npm ci && npm run build && cd ..
go vet ./...
go test ./...
```

Set `TERMINYXX_DATA_DIR=<dir>` to keep the database and `known_hosts` somewhere else while experimenting.

## Project layout

```
app.go, app_security.go   Wails-bound API exposed to the UI
internal/connection       SSH, jump hosts, tunnels, PTY, SFTP, Telnet/serial, host keys, auth
internal/recording        Session recordings (asciicast v2), playback data, search
internal/syncfile         Encrypted sync file format
internal/store            SQLite storage, migrations, OS keychain secrets
internal/importers        Import from other SSH clients
internal/security         App lock, biometrics, masking, policy
internal/capture          Screen-capture protection and detection
internal/rdp              Native RDP launchers
frontend/                 React 19 + TypeScript + Tailwind UI
```

See [CLAUDE.md](CLAUDE.md) for a deeper architecture guide.

## Releasing

Bump `info.productVersion` in `wails.json`, then push a tag:

```bash
git tag v0.2.0 && git push origin v0.2.0
```

The release workflow builds Windows and macOS (each x64 and ARM64), packages the installer with
Inno Setup and publishes everything with checksums. A tag with a suffix (`v0.2.0-rc1`) becomes a prerelease.

## Roadmap

- Saved profiles for Telnet and serial sessions
- `ProxyJump` import from OpenSSH configs
- Pageant support

## License

[MIT](LICENSE) © Intteger157
