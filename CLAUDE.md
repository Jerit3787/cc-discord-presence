# CLAUDE.md - Project Context for Claude Code

## Project Overview

**cc-discord-presence** is a Discord Rich Presence plugin for Claude Code. It displays real-time session information on Discord, including project name, git branch, model, session duration, token usage, and cost.

## Tech Stack

- **Language**: Go 1.25
- **Key Dependencies**:
  - `github.com/fsnotify/fsnotify` - Cross-platform file watching
  - `github.com/Microsoft/go-winio` - Windows named pipe support (Discord IPC)
  - `github.com/syndtr/goleveldb` - Read-only access to the desktop app's Local Storage for cloud sessions

## Project Structure

```
cc-discord-presence/
├── main.go               # Main entry - session tracking, data parsing, presence updates
├── cloud_session.go      # Desktop-app cloud session detection (local storage reader)
├── session_lifecycle.go  # Cloud session liveness and PID file cleanup
├── claudecode*.go        # Finds running Claude Code processes (per platform)
├── discord/
│   ├── client.go         # Discord IPC client, Conn interface, presence logic
│   ├── conn_unix.go      # Unix socket connection (macOS/Linux)
│   └── conn_windows.go   # Named pipe connection (Windows, uses go-winio)
├── scripts/
│   ├── build.sh          # Cross-compile binaries for all platforms
│   ├── start.sh          # Plugin hook: starts daemon on SessionStart
│   ├── stop.sh           # Plugin hook: stops daemon on SessionEnd
│   ├── statusline-wrapper.sh  # Wrapper script (copied to ~/.claude/)
│   └── setup-statusline.sh    # One-time setup for statusline integration
├── hooks/
│   ├── hooks.json        # Registers the hooks module (empty "hooks" keeps older versions loading)
│   └── register.ts       # Hooks module: writes discord-presence-module.json
├── .claude-plugin/
│   └── plugin.json       # Plugin manifest with SessionStart/SessionEnd hooks
├── go.mod
└── go.sum
```

## Key Concepts

### Discord IPC Protocol
- Unix socket at `/tmp/discord-ipc-{0-9}` (macOS/Linux)
- Named pipe on Windows
- Frame format: `[opcode:4 LE][length:4 LE][JSON payload]`
- Opcodes: 0 = Handshake, 1 = Frame

### Session Data Sources (Priority Order)

A hooks-module or statusline file is skipped while a session transcript (not a subagent's) has been written more than `IdleTimeout` after it.

1. **Cloud Sessions** (Claude desktop app Local Storage)
   - Checked first because cloud sessions leave no local transcript
   - Only used while the Claude desktop app process is running
   - Reads Chromium's LevelDB at `~/Library/Application Support/Claude/Local Storage/leveldb`
   - Provides: cloud session activity, model, and cost
   - Cloud project/token data lives on the VM, so the presence shows "Cloud session"
   - Only wins while more recently active than the local session

2. **Hooks Module** (`~/.claude/discord-presence-module.json`)
   - Most accurate local source - Claude Code's own figures via the hooks module API
   - Zero configuration; runs in every host that loads hooks modules (terminal, desktop app, IDEs)
   - Same JSON shape as the statusline data; blanked to `{}` on session end

3. **Statusline Data** (`~/.claude/discord-presence-data.json`)
   - Same accuracy, for Claude Code versions without hooks modules
   - Requires user to configure statusline wrapper

4. **JSONL Fallback** (`~/.claude/projects/<encoded-path>/*.jsonl`)
   - Zero configuration needed
   - Parses session transcript files
   - Names the project after the `cwd` matching the transcript's folder name (sessions move; `cwd` also follows subfolders)
   - Cost is an estimate from the `modelPricing` table in `main.go`; add new models there (unknown ones are priced at the default rate)
   - Finds most recently modified file (handles multiple instances)
   - Uses sticky selection so concurrent sessions do not flicker

### Plugin Hooks
- **SessionStart**: Launches daemon via `scripts/start.sh`
- **SessionEnd**: Stops daemon via `scripts/stop.sh`
- Uses PID file at `~/.claude/discord-presence.pid`
- `scripts/start.ps1`/`stop.ps1` aren't run by the hooks (Windows runs the `.sh` scripts through Git Bash): they start and stop the daemon by hand, for systems without Git Bash, and track no sessions

### Session Tracking (Platform-specific)
- **macOS/Linux**: PID-based tracking via files in `~/.claude/discord-presence-sessions/`
- **Windows**: One marker per session id in `~/.claude/discord-presence-sessions/`, read from the hook input (PPID unreliable on Windows). SessionStart runs again after `/compact` for the same id, so markers can't drift the way a refcount did. A marker whose transcript hasn't changed for 12 hours is dropped (a crashed session never runs SessionEnd)
- **Both**: Sessions started before the plugin was installed (or by an older version) have no marker. When the last marker goes, `stop.sh` still keeps the daemon while another Claude Code process runs (`claude.exe` / `claude`; the ending session's own process counts as one). `stop.sh` records ended sessions in `~/.claude/discord-presence-ended/` (one file per session id); the JSONL fallback skips them unless their transcript changed after they ended (resumed)
- **Daemon**: lists running Claude Code processes itself (`claudecode_*.go`) and exits `ExitGrace` (30 s) after the last one is gone, which covers windows closed without SessionEnd. It never exits that way on a system where it never found a Claude Code process
- **Not sessions**: helpers `claudeCodeHelper` recognizes by their arguments (Claude in Chrome's `--chrome-native-host`, which runs as long as Chrome does; `claude mcp serve`) and, on Windows, the desktop app (also `claude.exe`, under `AnthropicClaude`). `stop.sh` (`is_helper`, PowerShell's `Win32_Process` on Windows) and the daemon skip the same ones; keep them in step

### Model Names
The JSONL fallback shows the display name ("Opus 4.5") that `formatModelName` derives from any model ID, including Bedrock and Vertex AI forms, so new models need no name change (only a price in `modelPricing`). The hooks module and statusline carry Claude Code's own display name and cost.

## Development Commands

```bash
go build -o cc-discord-presence .   # Build binary
go run .                             # Run directly
./cc-discord-presence                # Run built binary
go test -v ./...                     # Run all tests
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines. Key points:
- Run `go test -v ./...` before submitting PRs
- Update CHANGELOG.md with your changes
- Contributors are credited in release notes

## Configuration

- Client ID `1455326944060248250` is hardcoded (shared "Clawd Code" Discord app)
- App icon set in Discord Developer Portal (used automatically for Rich Presence)

## Important Notes

- Polls every 3 seconds + uses file watcher
- Discord must be running for RPC to connect; the daemon connects whenever Discord starts, reconnects after it restarts, and then sends the current activity again
- Graceful shutdown on SIGINT/SIGTERM
- The daemon changes its working directory to `~/.claude` at startup: the hook starts it in the project's directory, which would keep an external drive from being ejected while it runs
- macOS's `pgrep` leaves out its own ancestors unless given `-a` (procps on Linux includes them, and its `-a` means something else): `stop.sh` passes it on macOS/BSD so the ending session, which runs the hook, is counted
- Shows nudge message when using JSONL fallback
- Tokens shown are context size (the last request's input, cached tokens included), not a session total
- Only pushes to Discord when the displayed text changes; the Discord client reconnects in the background and re-sends the last activity (`KeepConnected`)
- A session whose data hasn't changed for `IdleTimeout` (15 minutes, longer than Claude Code's 10-minute cap on a Bash command) shows as "Idling in" while Claude Code runs, and is cleared when it doesn't; no session data clears the card
- The daemon exits 30s (`ExitGrace`) after the last Claude Code process is gone and no cloud session is active
- Hooks-module/statusline sessions are sticky for 75s even though each source uses one last-writer-wins file
- Discord IPC has a background read loop for PING/CLOSE/ERROR and 5s I/O deadlines
- The JSONL fallback's cost is an estimate from `modelPricing` in main.go (upstream shows none there)
- start.sh checks for and starts the daemon under a lock (`~/.claude/discord-presence-start.lock`, created with bash's `noclobber`, which is atomic; `mkdir` isn't with uutils on Ubuntu 26.04), so sessions starting together don't each start one. A script that waits 8 s without it exits and leaves the daemon to the holder; a lock older than the 60 s SessionStart hook timeout (plugin.json) is stale and broken. Change `LOCK_STALE_SECONDS` with that timeout
- start.sh/start.ps1 re-download the binary when `<binary>.version` doesn't match `VERSION`, and stop a running daemon from another release first

## Releasing

Binaries are downloaded from GitHub Releases by the start scripts, into `~/.claude/bin/` (outside the plugin folder, so `claude plugin update` never replaces them). The scripts re-download when `<binary>.version` doesn't match their version.

Never push a version bump to `main` before that release is published: users update from `main`, and its start scripts download exactly the version they name. To release, use the release skill (`.claude/skills/release/SKILL.md`).
