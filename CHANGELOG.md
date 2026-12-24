# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.0.13] - 2026-12-25

### Fixed
- A session read from its transcript is named after its project, not the folder
  it first ran in, when it has since moved.

### Contributors
- **Danish Hakim** ([@Jerit3787](https://github.com/Jerit3787)) - project name
  fix for moved sessions

## [1.0.12] - 2026-12-25

### Fixed
- A hooks-module or statusline file left behind by a closed or idle session no
  longer hides newer sessions: once a session's transcript is 15 minutes ahead
  of the file, the transcript is shown.

### Contributors
- **Danish Hakim** ([@Jerit3787](https://github.com/Jerit3787)) - fix for
  outdated data files

## [1.0.11] - 2026-12-25

### Changed
- **Merged upstream `v1.0.8`** (`tsanva/cc-discord-presence`, its 1.0.7 and
  1.0.8 releases; those numbers are unrelated to this fork's 1.0.7 and 1.0.8).
- The daemon now exits 30 seconds after the last Claude Code process is gone
  and no cloud session is active, replacing the session-registry check. This
  applies to manually started daemons too.
- Windows sessions are tracked with one marker per session id instead of a
  refcount. `start.ps1` and `stop.ps1` are manual start/stop scripts only.
- Unlike upstream, the JSONL fallback still shows an estimated cost.

### Fixed
- A session without activity for 15 minutes shows as "Idling in" while Claude
  Code is open, and is cleared otherwise. Closed sessions are no longer picked
  up again from their transcripts.
- The elapsed timer counts from the start of the session, or of the current
  stretch of work.
- `<synthetic>` notices no longer replace the model and token count, and
  Bedrock and Vertex AI model IDs are named and priced correctly.
- On Windows the daemon writes its own log, including panics.
- The daemon no longer keeps the project's volume busy.
- `stop.sh` keeps the daemon while another Claude Code session runs, and its
  fallback only stops daemon binaries.
- The estimated cost counted each response once per transcript line (about one
  line per content block), inflating it severalfold.
- Added prices for Opus 5.6 and 5.5, Sonnet 5.6 and 5.5, Haiku 5.5 (including
  its higher rate for long prompts), Fable 5.2 and Mythos; corrected Opus 4.5
  and the cache-read price of newer models; 1-hour cache writes are now charged
  at 2× input.
- The hooks module's figures are used when its file and the statusline file
  carry the same timestamp.

### Contributors
- **Danish Hakim** ([@Jerit3787](https://github.com/Jerit3787)) - merge of
  upstream v1.0.8 and cost estimate fixes
- **tsanva** ([@tsanva](https://github.com/tsanva)) - the upstream v1.0.7 and
  v1.0.8 changes merged here

## [1.0.10] - 2026-11-02

### Fixed
- **Concurrent sessions no longer flicker** between the hooks-module and
  statusline sources. The daemon holds the current session for
  `StickyQuietPeriod` even though those sources use one last-writer-wins file.
- **Discord IPC now has a background read loop.** It handles PING/PONG,
  surfaces ERROR responses, and marks the connection dead on CLOSE/EOF so the
  next update reconnects. I/O deadlines prevent a hung Discord from blocking
  shutdown.
- **Windows refcount is validated against running Claude processes** instead of
  trusting a number left by a crash, and start/stop serialize refcount updates
  with a named mutex.
- **Startup scripts are lock-protected** so two sessions cannot launch duplicate
  daemons or race on the binary download. The start hook timeout is 60s to cover
  a slow update.
- **`setup-statusline.sh` now backs up the whole statusLine object**, preserves
  extra keys, refuses to overwrite an existing `statusline.sh`, and only reports
  success when the settings update actually succeeded.
- **JSONL cost is accumulated per model** instead of pricing all historical
  tokens at the last model used.
- **A newest transcript with no assistant data no longer hides older valid
  sessions.**
- **Cloud Local Storage reads** retry a racing snapshot once, cache for 15s,
  accept older Chromium key formats, and choose deterministically between equal
  timestamps or multiple databases.
- **PowerShell state files are validated** before use, so a corrupt PID or
  refcount cannot abort the hooks.

## [1.0.9] - 2026-11-02

### Fixed
- **Hooks module failed validation and did not load.** It registered the
  non-existent `session.end` event; use `classic.SessionEnd`. It also called
  `$.session.root()`, which is not available on every supported Claude Code
  version; it now uses `cwd` for the project path. Model display names handle
  major-only IDs, and missing usage fields no longer produce invalid JSON.
- **Discord IPC could desynchronize or crash on malformed input.** Frames are
  read with `io.ReadFull`, writes handle short writes, incoming frames are
  capped at 1 MiB, and the handshake must be a real READY dispatch (CLOSE
  responses become errors). Connection state is mutex-protected and handshake/
  activity I/O has a 5-second deadline.
- **Presence could stay blank after Discord restarted** while the activity text
  was unchanged. It is now re-sent every 30 seconds as a heartbeat, which also
  triggers reconnect.
- **Cloud sessions could keep a stale presence after the desktop app closed.**
  Cloud data is only used while the Claude desktop app process is running, the
  Local Storage snapshot is cached, and a failed read is treated as unknown
  rather than "no session".
- **One malformed cloud record could hide every cloud session.** Durability and
  pill records are decoded independently.
- **A stale hooks-module file could mask a newer statusline session.** The
  newer of the two files now wins, and the module is still preferred on ties.
- **SessionStart ran for compaction events**, inflating the Windows refcount;
  the hook now only runs for startup/resume/clear/fork.
- **Manually started daemons could exit while a local session was live.**
  Automatic idle exit is now limited to plugin-managed daemons.
- **PID files and the sessions directory were handled unsafely.** The daemon
  removes its own PID file on idle exit; start/stop verify the PID belongs to
  the daemon before trusting or killing it; stop no longer deletes a directory
  that a concurrent start may have just populated.
- **Model IDs with a context qualifier** such as `claude-opus-4-8[1m]` now use
  the correct pricing, and `999999` formats as `1.0M` instead of `1000.0K`.
- Statusline wrapper no longer prints a blank line when jq returns an empty
  result.

## [1.0.8] - 2026-11-02

### Fixed
- **Stale Discord presence after Claude closed.** The daemon is detached from
  the app and only the plugin's `SessionEnd` hook stopped it, so closing the
  desktop app abnormally (or starting the daemon manually) left the last
  project on Discord forever. It now checks the session registry and, after 30
  seconds with no live local session or active cloud session, clears the
  presence and exits.

## [1.0.7] - 2026-11-02

### Changed
- **Merged upstream `v1.0.6`**, bringing the hooks module, the Windows daemon
  start fix, and the update handling from `tsanva/cc-discord-presence`.
- The **hooks module** (`hooks/register.ts`) is now the primary local data
  source. It writes `~/.claude/discord-presence-module.json` on session start,
  prompt submit, each tool call, and each response, and clears it on session
  end. The statusline file is the fallback for Claude Code versions without
  hooks modules; JSONL remains the last resort.
- Tokens shown are now the **context size** (the last request's input, cached
  tokens included) for every data source, instead of input + output.
- The daemon only pushes to Discord when the displayed text changes.
- Reliability-fork behaviour is retained: sticky session selection, automatic
  Discord reconnect, verified session counting, model names derived from the
  model ID, cache-aware cost pricing, and large-transcript-line parsing.
- Cloud-session detection (released as fork `1.0.6`) now also counts
  hooks-module activity when deciding whether a local session is newer.

### Fixed
- Windows: the daemon now starts (`start.ps1` uses a separate `.log.err` file),
  and `start.ps1`/`stop.ps1` only trust a PID that belongs to the daemon.
- Start scripts re-download the binary when the installed one is from another
  release, and restart a running daemon from an older release, so
  `claude plugin update` actually reaches the daemon.

### Contributors
- Yehor ([@10kkyvl](https://github.com/10kkyvl)) - Windows daemon start fix

## [1.0.6] - 2026-11-02

### Added
- **Claude Code cloud sessions** started from the Claude desktop app are now
  detected. They previously left no local transcript, so the presence kept
  showing the last local session. The daemon reads the desktop app's local
  storage (never the network) for cloud-session activity, model, and cost, and
  shows "Cloud session" with a `cloud` marker because cloud projects and token
  counts are not stored on this machine.

## [1.0.5] - 2026-09-11

### Fixed
- **Token / cost total froze and never updated** for sessions whose transcript
  contained a line larger than 1 MB (pasted images, large file reads or diffs).
  `bufio.Scanner` aborts the entire scan on the first oversized line, so parsing
  stopped there permanently. Replaced with a buffered reader that grows to fit
  each line, so every message is counted regardless of line size.
- `start.ps1` (Windows) gained the same binary version check as `start.sh`.

### Changed
- The displayed token count is back to cumulative input + output only. Cache
  tokens (added to the count in 1.0.4) still feed the cost estimate but ran to
  billions on long sessions and swamped the headline number.

## [1.0.4] - 2026-09-10

Reliability fork ([Jerit3787/cc-discord-presence](https://github.com/Jerit3787/cc-discord-presence)).

### Fixed
- **Presence flickering between projects** when several Claude Code sessions run
  at once. Selection is now sticky: the displayed session only changes after the
  current one has been quiet (no transcript writes) for 75s, then switches to
  whichever session is now most active.
- **Daemon exited permanently when Discord was not running** at session start
  (`os.Exit(1)`). It now retries the connection every 15s, and reconnects
  automatically if the IPC pipe breaks mid-session (Discord quit/restarted).
- **Session count drift.** A tracked PID is now verified to still be a `claude`
  process before it is counted, so PID reuse no longer keeps ended sessions
  "active" and prevents the daemon from ever shutting down.
- **Stale binary after an update.** `start.sh` only fetched the binary when it
  was missing, so `plugin update` kept running the old one. It now tracks the
  installed version and re-downloads (and restarts the daemon) on a mismatch.
- **Blank status line** when enabling the statusline integration without an
  existing `~/.claude/statusline.sh`. The wrapper now renders a default
  "dir | model | cost" line.

### Changed
- Model display names are derived from the model ID (e.g. `claude-sonnet-5` ->
  "Sonnet 5") instead of a hardcoded table that goes stale on every release.
  Added current-generation pricing entries.
- JSONL fallback prices cache-read and cache-creation tokens relative to the
  input rate for a closer cost estimate.
- Discord elapsed timer uses the real session start (first transcript timestamp)
  rather than daemon uptime.

## [1.0.3] - 2026-01-20

### Added
- Windows support with native named pipe IPC ([@8bury](https://github.com/8bury)) [#2](https://github.com/tsanva/cc-discord-presence/pull/2)
  - PowerShell start script (`start.ps1`)
  - Windows binary cross-compilation
  - go-winio for named pipe communication
- Comprehensive test suite for both main package and discord client
  - `main_test.go`: Tests for calculateCost, formatModelName, formatNumber, readStatusLineData, parseJSONLSession, path decoding, findMostRecentJSONL
  - `discord/client_test.go`: Tests for IPC protocol, SetActivity, send/receive, frame format verification

### Contributors
- pedro ([@8bury](https://github.com/8bury)) - Windows support
- Claude ([@claude](https://github.com/claude)) - Test suite

## [1.0.2] - 2025-12-31

### Fixed
- Replaced reference counting with PID-based session tracking
  - Previous refcount could drift if sessions crashed or were killed
  - Now each session registers with its PID in `~/.claude/discord-presence-sessions/`
  - Orphaned sessions (dead PIDs) are automatically cleaned up
  - Self-healing: no manual intervention needed after crashes

## [1.0.1] - 2025-12-31

### Fixed
- Multi-instance support: daemon now stays running when multiple Claude Code instances are open
  - Added reference counting to track active instances
  - Daemon only stops when all instances are closed

## [1.0.0] - 2025-12-30

### Added
- Initial release
- Discord Rich Presence showing project name, git branch, model, tokens, and cost
- Two data sources: statusline integration (accurate) and JSONL fallback (zero-config)
- Cross-platform support: macOS (arm64/amd64), Linux (amd64/arm64), Windows (amd64)
- Automatic binary download on first run
- GitHub Actions workflow for automated releases

[Unreleased]: https://github.com/Jerit3787/cc-discord-presence/compare/v1.0.13...HEAD
[1.0.13]: https://github.com/Jerit3787/cc-discord-presence/compare/v1.0.12...v1.0.13
[1.0.12]: https://github.com/Jerit3787/cc-discord-presence/compare/v1.0.11...v1.0.12
[1.0.11]: https://github.com/Jerit3787/cc-discord-presence/compare/v1.0.10...v1.0.11
[1.0.8]: https://github.com/tsanva/cc-discord-presence/compare/v1.0.7...v1.0.8
[1.0.7]: https://github.com/tsanva/cc-discord-presence/compare/v1.0.6...v1.0.7
[1.0.6]: https://github.com/tsanva/cc-discord-presence/compare/v1.0.5...v1.0.6
[1.0.5]: https://github.com/tsanva/cc-discord-presence/compare/v1.0.4...v1.0.5
[1.0.4]: https://github.com/tsanva/cc-discord-presence/compare/v1.0.3...v1.0.4
[1.0.3]: https://github.com/tsanva/cc-discord-presence/compare/v1.0.2...v1.0.3
[1.0.2]: https://github.com/tsanva/cc-discord-presence/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/tsanva/cc-discord-presence/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/tsanva/cc-discord-presence/releases/tag/v1.0.0
