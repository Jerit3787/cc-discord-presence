# Clawd Code - Discord Rich Presence for Claude Code

Show your Claude Code session on Discord! Display your current project, git branch, model, session time, token usage, and cost in real-time.

> **Reliability fork** of [tsanva/cc-discord-presence](https://github.com/tsanva/cc-discord-presence).
> Adds sticky session selection (no more flickering between projects when
> multiple Claude Code sessions run at once), automatic Discord reconnect, a
> self-healing session counter, model names derived from the model ID, and
> cloud-session detection. Since 1.0.7 it also includes upstream's hooks module,
> Windows daemon fix, and update handling.
> See the [changelog](CHANGELOG.md).

## Platform Support

| Platform | Status |
|----------|--------|
| macOS (Apple Silicon) | ✅ Tested |
| macOS (Intel) | ⚠️ Untested |
| Linux (x64) | ⚠️ Untested |
| Linux (ARM64) | ⚠️ Untested |
| Windows (x64) | ✅ Tested |
| Windows (ARM64) | ⚠️ Untested |

> **Note**: macOS Intel and Linux should work but haven't been verified. Please [report problems](https://github.com/Jerit3787/cc-discord-presence/issues).
>
> **Windows users**: Requires [Git Bash](https://git-scm.com/downloads) (included with Git for Windows) for automatic plugin hooks. Alternatively, run `scripts/start.ps1` by hand: the daemon exits by itself after Claude Code quits, and `scripts/stop.ps1` stops it sooner. WSL won't work as Discord runs on the Windows host.

## Features

- **Session Time** - Shows how long you've been coding with Claude
- **Project Name** - Displays the current project you're working on
- **Git Branch** - Shows your current git branch
- **Model Name** - Shows which Claude model you're using (derived from the model ID, e.g. "Sonnet 5")
- **Context Size** - Tokens in Claude's context window right now (cached tokens included)
- **Total Cost** - Claude Code's own figure (from the hooks module or the statusline), or an estimate from session files
- **Cloud Sessions** - Detects Claude Code cloud sessions from the Claude desktop app

## Installation

### As a Claude Code Plugin (Recommended)

```bash
# Add the marketplace
claude plugin marketplace add Jerit3787/cc-discord-presence

# Install the plugin
claude plugin install cc-discord-presence@cc-discord-presence
```

That's it! The plugin will automatically start when you begin a Claude Code session and stop when you exit.

### Updating

```bash
claude plugin marketplace update cc-discord-presence
claude plugin update cc-discord-presence@cc-discord-presence
```

Then start a new Claude Code session. The plugin's start script notices that the daemon in `~/.claude/bin/` is from an older release, stops it, downloads the matching one and starts it.

> **Upgrading from 1.0.4 or earlier:** `claude plugin update` only replaces the plugin's own files. The daemon binary lives in `~/.claude/bin/` and, before 1.0.5, was downloaded once and never updated, so you may still be running the daemon from your first install. Updating to 1.0.5 or later fixes this automatically on your next session start. If Discord still doesn't show your project afterwards, delete `~/.claude/bin/cc-discord-presence-*` and start a new session. If you had set up the statusline integration, it keeps working, but on current Claude Code it's no longer needed.

### Manual Installation

```bash
# Clone and build
git clone https://github.com/Jerit3787/cc-discord-presence.git
cd cc-discord-presence
go build -o cc-discord-presence .

# Run manually
./cc-discord-presence
```

## How It Works

The app reads session data from four sources. Cloud sessions are checked first; otherwise it uses the hooks module, then the statusline file, then JSONL. A hooks module or statusline file is skipped once a session's JSONL file is 15 minutes ahead of it:

### 1. Hooks Module (Zero Config, Most Accurate)

The plugin ships a Claude Code hooks module (`hooks/register.ts`) that writes the session's project, model, context size and cost to `~/.claude/discord-presence-module.json` using Claude Code's own figures. It runs in the terminal, the Claude desktop app and IDE extensions on Claude Code versions with hooks module support, and needs no setup. It updates when a session starts, when you send a prompt, after each tool call, after each response, and clears its data when the session ends.

### 2. Statusline Integration (Older Claude Code Versions)

On Claude Code versions without hooks modules, you can configure the statusline integration for the same accuracy. On current versions it isn't needed.

### 3. JSONL Fallback

As a last resort, the app parses Claude Code's session files from `~/.claude/projects/`. They don't record a cost, so it is estimated from API list prices (see [Token Pricing](#token-pricing)).

### 4. Cloud Sessions (Claude Desktop App)

Cloud sessions run on Anthropic's infrastructure and do not write a transcript to
`~/.claude/projects/`. When the Claude desktop app is running, the daemon reads
its local storage (only on this machine — nothing is sent anywhere) to detect a
recently active cloud session. Cloud sessions show the model and cost, but not
the project name or token count, because those details stay on the cloud VM.
Cloud data is ignored once the desktop app is closed, so its presence does not
linger.

A cloud session only takes over the presence while it is more recently active
than your local session; new local activity takes the presence back.

> Cloud detection needs the presence daemon to be running. It normally starts
> with any local Claude Code session; if you only use cloud sessions, start it
> manually (`./cc-discord-presence`).

The daemon clears the Discord presence and exits 30 seconds after the last
Claude Code process is gone and no cloud session is active, so an abnormal app
close does not leave stale presence behind. A session with no activity for 15
minutes shows as "Idling in" while Claude Code is still open.

<a name="statusline-setup"></a>
#### Statusline Setup (Optional)

Only needed on Claude Code versions without hooks module support.

**Automatic Setup (Recommended)**:

Run the setup script (requires `jq`):
```bash
# Find your plugin directory and run setup
~/.claude/plugins/cache/*/cc-discord-presence/*/scripts/setup-statusline.sh
```

Or if you have the repo cloned:
```bash
./scripts/setup-statusline.sh
```

The setup script will:
- Copy `statusline-wrapper.sh` to `~/.claude/`
- Update your `~/.claude/settings.json` automatically
- Back up any existing statusline to `~/.claude/statusline.sh`

**Manual Setup**: If you prefer, edit `~/.claude/settings.json`:
```json
{
  "statusLine": {
    "command": "~/.claude/statusline-wrapper.sh",
    "type": "command"
  }
}
```

Then copy `scripts/statusline-wrapper.sh` to `~/.claude/statusline-wrapper.sh`.

**Note**: Restart Claude Code after setup for changes to take effect.

#### Verifying Your Setup

Check which data source is being used by viewing the daemon log:
```bash
cat ~/.claude/discord-presence.log
```

You'll see one of:
- `✓ Found active session: project-name (using hooks module)` - Best accuracy, no setup
- `✓ Found active session: project-name (using statusline data)` - Same accuracy, for older Claude Code versions
- `✓ Found active session: project-name (using JSONL fallback)` - Working, but cost is estimated; update Claude Code or set up the statusline
- `✓ Found active session: Cloud session (using cloud session data)` - Claude desktop app cloud session

## Discord Presence Display

```
┌─────────────────────────────────┐
│ Clawd Code                      │
│ Working on: my-project (main)   │
│ Sonnet 5 | 1.5M tokens | $0.1234│
│ 00:45:30 elapsed                │
└─────────────────────────────────┘
```

## Requirements

- [Discord](https://discord.com) desktop app running
- [Claude Code](https://claude.ai/code) installed
- Go 1.25+ (only for building from source)

## Building from Source

```bash
# Build for current platform
go build -o cc-discord-presence .

# Cross-compile for all platforms
mkdir -p bin
GOOS=darwin GOARCH=arm64 go build -o bin/cc-discord-presence-darwin-arm64 .
GOOS=darwin GOARCH=amd64 go build -o bin/cc-discord-presence-darwin-amd64 .
GOOS=linux GOARCH=amd64 go build -o bin/cc-discord-presence-linux-amd64 .
GOOS=linux GOARCH=arm64 go build -o bin/cc-discord-presence-linux-arm64 .
GOOS=windows GOARCH=amd64 go build -o bin/cc-discord-presence-windows-amd64.exe .
```

## Token Pricing

Cost from the JSONL fallback is an **estimate**. It uses first-party Claude API
list pricing ([source](https://platform.claude.com/docs/en/about-claude/pricing)),
per 1M tokens:

| Model | Input | Output | Cache read |
|-------|-------|--------|------------|
| Fable / Mythos 5.2 | $8.00 | $40.00 | $0.20 |
| Fable / Mythos 5.1 | $10.00 | $50.00 | $0.25 |
| Fable / Mythos 5 | $10.00 | $50.00 | $1.00 |
| Opus 5.6 / 5.5 | $4.00 | $20.00 | $0.20 |
| Opus 5 / 4.8 / 4.7 / 4.6 / 4.5 | $5.00 | $25.00 | $0.50 |
| Opus 4.1 / 4 | $15.00 | $75.00 | $1.50 |
| Sonnet 5.6 / 5.5 | $2.00 | $10.00 | $0.10 |
| Sonnet 5 | $2.00 | $10.00 | $0.20 |
| Sonnet 4.6 / 4.5 / 4 | $3.00 | $15.00 | $0.30 |
| Haiku 5.5, prompts up to 100K | $0.10 | $0.50 | $0.01 |
| Haiku 5.5, prompts over 100K | $0.50 | $2.50 | $0.05 |
| Haiku 4.5 | $1.00 | $5.00 | $0.10 |
| Haiku 3.5 | $0.80 | $4.00 | $0.08 |
| _unrecognized_ | $3.00 | $15.00 | $0.30 |

Cache writes cost 1.25× the input rate when kept 5 minutes and 2× when kept an
hour. Each response is counted once, however many transcript lines it spans. The
estimate leaves out fast mode and US-only inference surcharges, web search fees
and subagents' own transcripts. The displayed token number is the context size
(the last request's input, cached tokens included). For exact figures, use the
hooks module or statusline integration — they report Claude Code's own
`total_cost_usd`.

## Advanced: Custom Discord App

By default, this uses a shared Discord application ("Clawd Code"). If you want to use your own:

1. Go to [Discord Developer Portal](https://discord.com/developers/applications)
2. Click "New Application" and name it
   > ⚠️ **Note**: Discord blocks trademarked names like "Claude Code"
3. Set an app icon in "General Information" (this appears in Rich Presence)
4. Copy the **Application ID** and update `ClientID` in `main.go`
5. Rebuild the binary

## Uninstallation

### Plugin Removal

```bash
claude plugin uninstall cc-discord-presence@cc-discord-presence
```

### Statusline Cleanup (if configured)

If you set up statusline integration, restore your original settings:

```bash
# Remove the wrapper script
rm ~/.claude/statusline-wrapper.sh

# Restore your original statusline in settings.json:
# Option 1: Point back to the default statusline.sh
jq '.statusLine.command = "~/.claude/statusline.sh"' ~/.claude/settings.json > ~/.claude/settings.json.tmp \
  && mv ~/.claude/settings.json.tmp ~/.claude/settings.json

# Option 2: Remove statusline config entirely
jq 'del(.statusLine)' ~/.claude/settings.json > ~/.claude/settings.json.tmp \
  && mv ~/.claude/settings.json.tmp ~/.claude/settings.json
```

Restart Claude Code after making changes.

## Privacy

This application runs entirely locally and does not collect any data. See [PRIVACY.md](PRIVACY.md) for details.

## License

MIT License - see [LICENSE](LICENSE) for details.

## Contributing

Contributions are welcome! Please see [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

**Before submitting a PR**, make sure to run the test suite:
```bash
go test -v ./...
```

## Acknowledgments

- [Anthropic](https://anthropic.com) for Claude
- [fsnotify](https://github.com/fsnotify/fsnotify) for file watching
- [go-winio](https://github.com/Microsoft/go-winio) for Windows named pipe support
- The Claude Code community
