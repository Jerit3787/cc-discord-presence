package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/tsanva/cc-discord-presence/discord"
)

const (
	// Discord Application ID for "Clawd Code"
	ClientID = "1455326944060248250"

	// Polling interval as fallback
	PollInterval = 3 * time.Second

	// StickyQuietPeriod is how long the currently displayed session must go
	// without transcript activity before the presence switches to a different
	// (more recently active) session. Prevents the presence from flickering
	// between projects when several Claude Code sessions run at once.
	StickyQuietPeriod = 75 * time.Second

	// IdleTimeout is how long a session can go without activity before the
	// card shows it as idle, or clears if Claude Code isn't running. It
	// outlasts the longest single tool call (Claude Code caps a Bash command
	// at 10 minutes), so a long build or test run still shows as working.
	IdleTimeout = 15 * time.Minute

	// ExitGrace is how long the daemon outlives the last Claude Code process,
	// for a terminal closed without its SessionEnd hook.
	ExitGrace = 30 * time.Second
)

// price is a model's list price in USD per million tokens. Cache writes cost a
// fixed multiple of the input price (see calculateCost); what a cache read
// costs differs by model.
type price struct{ Input, Output, CacheRead float64 }

// modelPricing is first-party Claude API list pricing. Keys are normalized
// model IDs (normalizeModelID), so "claude-sonnet-4-5-20241022" and
// "claude-sonnet-4-5" share an entry. Unknown IDs fall back to defaultPricing.
// Source: https://platform.claude.com/docs/en/about-claude/pricing
var modelPricing = map[string]price{
	"claude-fable-5-2":  {8.0, 40.0, 0.20},
	"claude-mythos-5-2": {8.0, 40.0, 0.20},
	"claude-fable-5-1":  {10.0, 50.0, 0.25},
	"claude-mythos-5-1": {10.0, 50.0, 0.25},
	"claude-fable-5":    {10.0, 50.0, 1.00},
	"claude-mythos-5":   {10.0, 50.0, 1.00},
	"claude-opus-5-6":   {4.0, 20.0, 0.20},
	"claude-opus-5-5":   {4.0, 20.0, 0.20},
	"claude-opus-5":     {5.0, 25.0, 0.50},
	"claude-opus-4-8":   {5.0, 25.0, 0.50},
	"claude-opus-4-7":   {5.0, 25.0, 0.50},
	"claude-opus-4-6":   {5.0, 25.0, 0.50},
	"claude-opus-4-5":   {5.0, 25.0, 0.50},
	"claude-opus-4-1":   {15.0, 75.0, 1.50},
	"claude-opus-4":     {15.0, 75.0, 1.50},
	"claude-sonnet-5-6": {2.0, 10.0, 0.10},
	"claude-sonnet-5-5": {2.0, 10.0, 0.10},
	"claude-sonnet-5":   {2.0, 10.0, 0.20},
	"claude-sonnet-4-6": {3.0, 15.0, 0.30},
	"claude-sonnet-4-5": {3.0, 15.0, 0.30},
	"claude-sonnet-4":   {3.0, 15.0, 0.30},
	"claude-haiku-5-5":  {0.10, 0.50, 0.01}, // see longPromptPricing
	"claude-haiku-4-5":  {1.0, 5.0, 0.10},
	"claude-haiku-3-5":  {0.8, 4.0, 0.08},
}

// longPromptPricing replaces a model's price for a request whose prompt,
// cached tokens included, is longer than over.
var longPromptPricing = map[string]struct {
	over int64
	price
}{
	"claude-haiku-5-5": {100_000, price{0.50, 2.50, 0.05}},
}

// defaultPricing is used when a model ID matches no known entry. Sonnet 4.6
// rates are a middle ground for an unrecognized model.
var defaultPricing = price{3.0, 15.0, 0.30}

// modelIDQualifierPattern matches a trailing context qualifier, e.g. "[1m]".
var modelIDQualifierPattern = regexp.MustCompile(`\[[^\]]*\]$`)

// modelIDDatePattern matches a trailing 8-digit snapshot date, e.g. "-20241022".
var modelIDDatePattern = regexp.MustCompile(`-\d{8}$`)

var (
	// claude-opus-4-5-20251101, claude-opus-5-5, claude-sonnet-4-20250514
	modelIDPattern = regexp.MustCompile(`^claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?$`)
	// claude-3-5-haiku-20241022
	oldModelIDPattern = regexp.MustCompile(`^claude-(\d+)(?:-(\d{1,2}))?-([a-z]+)(?:-\d{8})?$`)
	// Bedrock's version suffix: us.anthropic.claude-sonnet-4-5-20250929-v1:0
	bedrockSuffix = regexp.MustCompile(`-v\d+(:\d+)?$`)
)

// parseModelID reads the family and version from a model ID, including the
// Bedrock and Vertex AI forms.
func parseModelID(id string) (family string, major, minor int, ok bool) {
	if i := strings.Index(id, "claude-"); i > 0 {
		id = id[i:] // us.anthropic.claude-…
	}
	id, _, _ = strings.Cut(id, "@") // claude-opus-4-5@20251101
	id = bedrockSuffix.ReplaceAllString(id, "")

	var majorStr, minorStr string
	if m := modelIDPattern.FindStringSubmatch(id); m != nil {
		family, majorStr, minorStr = m[1], m[2], m[3]
	} else if m := oldModelIDPattern.FindStringSubmatch(id); m != nil {
		family, majorStr, minorStr = m[3], m[1], m[2]
	} else {
		return "", 0, 0, false
	}
	major, _ = strconv.Atoi(majorStr)
	minor, _ = strconv.Atoi(minorStr)
	return family, major, minor, true
}

// normalizeModelID reduces a model ID, in any of the forms parseModelID
// reads, to its price table key: "claude-<family>-<major>[-<minor>]". Other
// IDs lose only a context qualifier and snapshot date.
func normalizeModelID(modelID string) string {
	modelID = modelIDQualifierPattern.ReplaceAllString(modelID, "")
	family, major, minor, ok := parseModelID(modelID)
	if !ok {
		return modelIDDatePattern.ReplaceAllString(modelID, "")
	}
	key := "claude-" + family + "-" + strconv.Itoa(major)
	if minor > 0 {
		key += "-" + strconv.Itoa(minor)
	}
	return key
}

func displayName(family string, major, minor int) string {
	name := strings.ToUpper(family[:1]) + family[1:] + " " + strconv.Itoa(major)
	if minor > 0 {
		name += "." + strconv.Itoa(minor)
	}
	return name
}

// StatusLineData matches Claude Code's statusline JSON structure. The hooks
// module (hooks/register.ts) writes the same shape to its own file.
type StatusLineData struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	Model     struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"model"`
	Workspace struct {
		CurrentDir string `json:"current_dir"`
		ProjectDir string `json:"project_dir"`
	} `json:"workspace"`
	Cost struct {
		TotalCostUSD       float64 `json:"total_cost_usd"`
		TotalDurationMS    int64   `json:"total_duration_ms"`
		TotalAPIDurationMS int64   `json:"total_api_duration_ms"`
	} `json:"cost"`
	ContextWindow struct {
		TotalInputTokens  int64 `json:"total_input_tokens"`
		TotalOutputTokens int64 `json:"total_output_tokens"`
	} `json:"context_window"`
}

// SessionData holds parsed session information
type SessionData struct {
	ProjectName string
	ProjectPath string
	GitBranch   string
	ModelName   string
	TotalTokens int64
	TotalCost   float64
	CostKnown   bool // false leaves the cost off the card
	StartTime   time.Time
	// LastActivity is when the session's data last changed: Claude Code
	// writes it on every prompt, tool call and response. Zero if unknown.
	LastActivity time.Time
	Idle         bool

	// IsCloud marks a Claude Code cloud session. Cloud transcripts and token
	// counts live on Anthropic's infrastructure, so only locally recorded
	// model and cost are available.
	IsCloud bool

	// sessionID identifies a hooks-module/statusline/cloud source for sticky
	// selection. It is not displayed.
	sessionID string
}

// Usage is the usage block of one API response, as Claude Code records it.
type Usage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	// CacheCreation splits the cache writes by how long they are kept
	CacheCreation struct {
		Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

// JSONLMessage represents a message entry in JSONL files
type JSONLMessage struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Cwd       string `json:"cwd"`
	Message   struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage Usage  `json:"usage"`
	} `json:"message"`
}

var (
	claudeDir        string
	projectsDir      string
	dataFilePath     string
	moduleFilePath   string
	endedDir         string // sessions stop.sh saw end, one empty file per session id
	sessionStartTime = time.Now()
	discordClient    *discord.Client
	currentSource    string
	nudgeShown       bool
	lastPresence     string

	// cloudSessionsSource is a variable so tests can make cloud detection
	// deterministic. The cached reader is used in production.
	cloudSessionsSource = readCloudSessionsCached

	// shownKey identifies the session currently on the presence ("sl:<id>" for
	// statusline data, "module:<id>" for the hooks module, "jl:<path>" for a
	// JSONL transcript, "cloud:<id>" for a cloud session). shownSince is when
	// that session first took the presence, used for the Discord elapsed timer.
	shownKey   string
	shownSince time.Time
)

// Where session data came from, in the order readSessionData tries them.
const (
	sourceCloud      = "cloud session data"
	sourceModule     = "hooks module"
	sourceStatusLine = "statusline data"
	sourceJSONL      = "JSONL fallback"
)

// markShown records which session is on the presence. When the session changes
// it resets the elapsed timer; otherwise it returns the existing start time.
func markShown(key string) time.Time {
	if key != shownKey {
		shownKey = key
		shownSince = time.Now()
	}
	return shownSince
}

// fileSessionCache is the hooks-module/statusline session currently selected.
// Those data sources each use a single last-writer-wins file, so when another
// concurrent session overwrites it, keep the previous session for
// StickyQuietPeriod instead of flickering between projects.
type fileSessionCache struct {
	data     *SessionData
	id       string
	source   string
	lastSeen time.Time
}

var fileSession fileSessionCache

// sessionEnded reports whether stop.sh saw the session end after it was last
// active (a resumed session is active again).
func sessionEnded(sessionID string, lastActive time.Time) bool {
	ended, err := os.Stat(filepath.Join(endedDir, sessionID))
	return err == nil && !lastActive.After(ended.ModTime())
}

// applyFileStickiness returns the file-backed session to display. It updates
// the cache when the same session is seen again and holds the previous session
// until it has been quiet for StickyQuietPeriod.
func applyFileStickiness(candidate *SessionData, source string) (*SessionData, string) {
	now := time.Now()
	if candidate == nil {
		return nil, ""
	}

	if fileSession.data != nil && fileSession.id == candidate.sessionID {
		candidate.StartTime = fileSession.data.StartTime
		fileSession.data = candidate
		fileSession.source = source
		fileSession.lastSeen = now
		return candidate, source
	}

	if shownKey == "file:"+fileSession.id && fileSession.data != nil &&
		!sessionEnded(fileSession.id, fileSession.data.LastActivity) &&
		time.Since(fileSession.lastSeen) < StickyQuietPeriod {
		return fileSession.data, fileSession.source
	}

	// The file says how long the session has run; failing that, count from
	// when it took the presence.
	takeover := markShown("file:" + candidate.sessionID)
	if candidate.StartTime.IsZero() {
		candidate.StartTime = takeover
	}
	fileSession = fileSessionCache{
		data:     candidate,
		id:       candidate.sessionID,
		source:   source,
		lastSeen: now,
	}
	return candidate, source
}

func init() {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error getting home directory: %v\n", err)
		os.Exit(1)
	}
	claudeDir = filepath.Join(home, ".claude")
	projectsDir = filepath.Join(claudeDir, "projects")
	dataFilePath = filepath.Join(claudeDir, "discord-presence-data.json")
	moduleFilePath = filepath.Join(claudeDir, "discord-presence-module.json")
	endedDir = filepath.Join(claudeDir, "discord-presence-ended")
}

// setupLog sends all output to the file named by "--log <path>". The Windows
// start script passes it because it can't redirect the daemon itself:
// Start-Process redirection makes the daemon inherit the hook's output pipe,
// and Claude Code then waits on the hook until it times out.
func setupLog(args []string) error {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--log" {
			f, err := os.OpenFile(args[i+1], os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
			if err != nil {
				return err
			}
			os.Stdout, os.Stderr = f, f
			return redirectStderr(f) // for a crash's panic message
		}
	}
	return nil
}

// leaveStartDirectory moves the daemon out of the directory it was started
// in: the SessionStart hook's, which is the project's. A process's working
// directory keeps its volume busy, and the daemon may outlive the session by
// ExitGrace or run for other sessions, so a project on an external drive
// couldn't be ejected after quitting Claude Code. Paths the daemon uses are
// absolute, and --log is opened before this.
func leaveStartDirectory() {
	for _, dir := range []string{claudeDir, filepath.Dir(claudeDir)} {
		if os.Chdir(dir) == nil {
			return
		}
	}
}

func main() {
	if err := setupLog(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "Error setting up the log file: %v\n", err)
	}
	leaveStartDirectory()

	fmt.Println(`
╔═══════════════════════════════════════════════════════════╗
║     Clawd Code - Discord Rich Presence                    ║
║     Show your Claude Code session on Discord!             ║
╚═══════════════════════════════════════════════════════════╝`)

	// Connect to Discord, now or whenever it starts, and again after it
	// restarts
	fmt.Println("🔗 Connecting to Discord...")
	discordClient = discord.NewClient(ClientID)
	discordClient.KeepConnected(PollInterval, func(format string, args ...any) {
		fmt.Printf(format+"\n", args...)
	})

	// Setup graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigChan
		fmt.Println("\n⏹ Shutting down...")
		discordClient.Close()
		os.Exit(0)
	}()

	// Try initial read and show data source
	if session := refreshPresence(); session != nil {
		fmt.Printf("✓ Found active session: %s (using %s)\n", session.ProjectName, currentSource)
	} else {
		fmt.Println("⏳ Waiting for Claude Code session...")
	}

	fmt.Println("🎮 Discord Rich Presence is now active! Press Ctrl+C to stop.")

	// Start watching for changes
	watchForChanges()
}

// fileNewer reports whether path a exists and is at least as new as path b (or
// b is missing). Equal times count: coarse file timestamps can give two quick
// writes the same one, and the hooks module should then win. It is used to avoid preferring a stale hooks-module file over a
// newer statusline file after an abnormal session exit.
func fileNewer(a, b string) bool {
	aInfo, err := os.Stat(a)
	if err != nil {
		return false
	}
	bInfo, err := os.Stat(b)
	if err != nil {
		return true
	}
	return !aInfo.ModTime().Before(bInfo.ModTime())
}

func readStatusLineData() *SessionData {
	return readPresenceFile(dataFilePath)
}

// readModuleData reads the file the plugin's hooks module writes. The module
// blanks it to "{}" when its session ends, which reads as no data.
func readModuleData() *SessionData {
	return readPresenceFile(moduleFilePath)
}

func readPresenceFile(path string) *SessionData {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil
	}

	var statusLine StatusLineData
	if err := json.Unmarshal(data, &statusLine); err != nil {
		return nil
	}

	if statusLine.SessionID == "" {
		return nil
	}

	projectPath := statusLine.Workspace.ProjectDir
	if projectPath == "" {
		projectPath = statusLine.Cwd
	}

	projectName := filepath.Base(projectPath)
	if projectName == "" || projectName == "." {
		projectName = "Unknown Project"
	}

	modelName := statusLine.Model.DisplayName
	if modelName == "" || modelName == statusLine.Model.ID {
		modelName = formatModelName(statusLine.Model.ID)
	}

	// The file records how long the session had run when it was written
	var startTime time.Time
	if ms := statusLine.Cost.TotalDurationMS; ms > 0 {
		startTime = info.ModTime().Add(-time.Duration(ms) * time.Millisecond).Truncate(time.Second)
	}

	return &SessionData{
		ProjectName: projectName,
		ProjectPath: projectPath,
		GitBranch:   getGitBranch(projectPath),
		ModelName:   modelName,
		// Context size: the last request's input, cached tokens included.
		TotalTokens: statusLine.ContextWindow.TotalInputTokens,
		TotalCost:   statusLine.Cost.TotalCostUSD,
		CostKnown:   true, // Claude Code's own figure
		StartTime:   startTime,
		sessionID:   statusLine.SessionID,

		LastActivity: info.ModTime(),
	}
}

func getGitBranch(projectPath string) string {
	if projectPath == "" {
		return ""
	}

	cmd := exec.Command("git", "-C", projectPath, "rev-parse", "--abbrev-ref", "HEAD")
	output, err := cmd.Output()
	if err != nil {
		return ""
	}

	branch := strings.TrimSpace(string(output))

	// If HEAD (no commits yet), try to get the branch name from symbolic-ref
	if branch == "HEAD" {
		cmd = exec.Command("git", "-C", projectPath, "symbolic-ref", "--short", "HEAD")
		output, err = cmd.Output()
		if err == nil {
			branch = strings.TrimSpace(string(output))
		}
	}

	return branch
}

// jsonlSession is one Claude Code transcript file with its decoded project path
// and last-modified time.
type jsonlSession struct {
	path        string
	projectPath string
	modTime     time.Time
}

// listJSONLSessions returns every transcript under ~/.claude/projects/, sorted
// most-recently-modified first.
func listJSONLSessions() ([]jsonlSession, error) {
	if _, err := os.Stat(projectsDir); os.IsNotExist(err) {
		return nil, fmt.Errorf("projects directory does not exist")
	}

	var files []jsonlSession

	err := filepath.WalkDir(projectsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // Skip errors
		}
		if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return nil
		}

		// Extract project path from the directory structure
		// ~/.claude/projects/<encoded-path>/<session>.jsonl
		// Encoded path uses dashes: -Users-vasantpns-Developer-project
		relPath, _ := filepath.Rel(projectsDir, path)
		parts := strings.SplitN(relPath, string(filepath.Separator), 2)
		if len(parts) < 1 {
			return nil
		}

		// Skip sessions stop.sh saw end, unless resumed since. The session id
		// is the transcript's name, or the folder of its subagent transcripts.
		if len(parts) == 2 {
			sessionID, _, _ := strings.Cut(parts[1], string(filepath.Separator))
			if sessionEnded(strings.TrimSuffix(sessionID, ".jsonl"), info.ModTime()) {
				return nil
			}
		}

		// Decode the project path
		// Claude Code encodes paths: / becomes -, and literal - becomes --
		// Example: /Users/foo/my-project -> -Users-foo-my--project
		// Must decode -- to - FIRST, then decode single - to /
		encodedPath := parts[0]
		// Use a placeholder for double dashes (escaped literal dashes)
		projectPath := strings.ReplaceAll(encodedPath, "--", "\x00")
		// Convert single dashes to path separators
		projectPath = strings.ReplaceAll(projectPath, "-", "/")
		// Restore literal dashes from placeholder
		projectPath = strings.ReplaceAll(projectPath, "\x00", "-")

		files = append(files, jsonlSession{
			path:        path,
			projectPath: projectPath,
			modTime:     info.ModTime(),
		})

		return nil
	})

	if err != nil {
		return nil, err
	}

	if len(files) == 0 {
		return nil, fmt.Errorf("no JSONL files found")
	}

	// Sort by modification time, most recent first
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})

	return files, nil
}

// findMostRecentJSONL returns the single most recently modified transcript.
func findMostRecentJSONL() (string, string, error) {
	files, err := listJSONLSessions()
	if err != nil {
		return "", "", err
	}
	return files[0].path, files[0].projectPath, nil
}

// orderedJSONLSessions returns transcripts in display order. The currently
// displayed transcript stays first while it is still active, so concurrent
// sessions do not flicker; otherwise the newest transcript is first.
func orderedJSONLSessions() ([]jsonlSession, error) {
	files, err := listJSONLSessions()
	if err != nil {
		return nil, err
	}

	if strings.HasPrefix(shownKey, "jl:") {
		currentPath := strings.TrimPrefix(shownKey, "jl:")
		for i, f := range files {
			if f.path == currentPath && time.Since(f.modTime) < StickyQuietPeriod {
				files[0], files[i] = files[i], files[0]
				break
			}
		}
	}
	return files, nil
}

// pickJSONLSession chooses which transcript to display.
func pickJSONLSession() (string, string, error) {
	files, err := orderedJSONLSessions()
	if err != nil {
		return "", "", err
	}
	return files[0].path, files[0].projectPath, nil
}

// projectDirUnsafe matches what Claude Code replaces with "-" to name the
// folder of a project's transcripts.
var projectDirUnsafe = regexp.MustCompile(`[^A-Za-z0-9]`)

// parseJSONLSession parses a JSONL file and extracts session data
func parseJSONLSession(jsonlPath, _ string) *SessionData {
	file, err := os.Open(jsonlPath)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil
	}

	var (
		totalCost     float64                    // of responses without an ID
		costByID      = make(map[string]float64) // of the others
		contextTokens int64
		lastModel     string
		projectPath   string
		firstCwd      string
		stretchStart  time.Time // first message of the current stretch of work
		lastAt        time.Time
	)

	// A transcript line can be many MB (pasted images, large file reads / diffs).
	// bufio.Scanner aborts the whole scan on the first line past its buffer cap,
	// which would freeze the token total at that point forever, so read
	// line-by-line with a Reader that grows to fit each line instead.
	reader := bufio.NewReaderSize(file, 256*1024)
	for {
		line, readErr := reader.ReadBytes('\n')

		if len(line) > 0 {
			var msg JSONLMessage
			if json.Unmarshal(line, &msg) == nil {
				// The timer counts from the start of the current stretch of
				// work: a gap longer than IdleTimeout (a session resumed
				// later) starts anew.
				if at, err := time.Parse(time.RFC3339Nano, msg.Timestamp); err == nil {
					if stretchStart.IsZero() || at.Sub(lastAt) > IdleTimeout {
						stretchStart = at
					}
					lastAt = at
				}
				// The project is the cwd the transcript is filed under. The
				// first one may be where the session started before it moved,
				// and later ones subfolders.
				if msg.Cwd != "" && projectPath == "" {
					if firstCwd == "" {
						firstCwd = msg.Cwd
					}
					if projectDirUnsafe.ReplaceAllString(msg.Cwd, "-") == filepath.Base(filepath.Dir(jsonlPath)) {
						projectPath = msg.Cwd
					}
				}
				// Only assistant messages carry model + usage. Claude Code
				// records its own notices (API errors, interruptions) as
				// assistant messages from model "<synthetic>".
				if msg.Type == "assistant" && msg.Message.Model != "" && !strings.HasPrefix(msg.Message.Model, "<") {
					lastModel = msg.Message.Model
					usage := msg.Message.Usage
					// Each content block of a response has its own line,
					// repeating the response's usage: count it once.
					if cost := calculateCost(lastModel, usage); msg.Message.ID == "" {
						totalCost += cost
					} else {
						costByID[msg.Message.ID] = cost
					}
					// Context size: the latest request's input, cached tokens included.
					contextTokens = usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens
				}
			}
		}

		if readErr != nil {
			break // io.EOF, or an unrecoverable read error
		}
	}

	if lastModel == "" {
		return nil
	}

	for _, cost := range costByID {
		totalCost += cost
	}
	modelName := formatModelName(lastModel)
	if projectPath == "" {
		projectPath = firstCwd // no match, as with a very long, shortened name
	}

	// Displayed token count is the context size (the last request's input,
	// cached tokens included), matching the hooks module and statusline sources.
	// Cost covers every response above, including cache pricing.
	displayTokens := contextTokens

	projectName := filepath.Base(projectPath)
	if projectName == "" || projectName == "." {
		projectName = "Unknown Project"
	}

	// A zero StartTime (no timestamps) tells the caller to substitute the
	// presence-takeover time.
	return &SessionData{
		ProjectName: projectName,
		ProjectPath: projectPath,
		GitBranch:   getGitBranch(projectPath),
		ModelName:   modelName,
		TotalTokens: displayTokens,
		TotalCost:   totalCost,
		CostKnown:   true, // estimated from the price table
		StartTime:   stretchStart,

		LastActivity: info.ModTime(),
	}
}

// Cache write prices relative to the model's input price.
const (
	cacheWrite5mMultiplier = 1.25
	cacheWrite1hMultiplier = 2.0
)

// calculateCost estimates what one response cost from its usage and the list
// price of its model.
func calculateCost(modelID string, usage Usage) float64 {
	model := normalizeModelID(modelID)
	pricing, ok := modelPricing[model]
	if !ok {
		pricing = defaultPricing
	}
	prompt := usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens
	if long, ok := longPromptPricing[model]; ok && prompt > long.over {
		pricing = long.price
	}

	// Writes not marked as 1-hour are 5-minute ones
	write1h := usage.CacheCreation.Ephemeral1hInputTokens
	write5m := usage.CacheCreationInputTokens - write1h

	const perMillion = 1_000_000.0
	cost := float64(usage.InputTokens) * pricing.Input
	cost += float64(usage.OutputTokens) * pricing.Output
	cost += float64(usage.CacheReadInputTokens) * pricing.CacheRead
	cost += float64(write5m) * pricing.Input * cacheWrite5mMultiplier
	cost += float64(write1h) * pricing.Input * cacheWrite1hMultiplier

	return cost / perMillion
}

// formatModelName converts a model ID to a display name, e.g.
// "claude-sonnet-4-5-20241022" -> "Sonnet 4.5", "claude-opus-5" -> "Opus 5".
func formatModelName(modelID string) string {
	modelID = modelIDQualifierPattern.ReplaceAllString(modelID, "")
	if family, major, minor, ok := parseModelID(modelID); ok {
		return displayName(family, major, minor)
	}

	// Last-resort tier-only fallback.
	for _, tier := range []string{"Opus", "Sonnet", "Haiku", "Fable"} {
		if strings.Contains(modelID, strings.ToLower(tier)) {
			return tier
		}
	}
	return "Claude"
}

// presenceFileHasSession reports whether a hooks-module or statusline file
// currently describes a session. The hooks module blanks its file to "{}" when
// the session ends; that write must not count as local activity.
func presenceFileHasSession(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var statusLine StatusLineData
	if err := json.Unmarshal(data, &statusLine); err != nil {
		return false
	}
	return statusLine.SessionID != ""
}

// latestLocalActivity returns the most recent modification time of the local
// data sources (hooks module, statusline file, or any transcript). Cloud
// sessions are only shown when their activity is newer than this, so returning
// to a local session takes the presence back.
func latestLocalActivity() time.Time {
	var latest time.Time

	for _, path := range []string{moduleFilePath, dataFilePath} {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(latest) && presenceFileHasSession(path) {
			latest = info.ModTime()
		}
	}
	// Use the newest transcript across all local sessions, not the sticky
	// display selection: activity in any local session should beat a cloud one.
	if files, err := listJSONLSessions(); err == nil && len(files) > 0 && files[0].modTime.After(latest) {
		latest = files[0].modTime
	}
	return latest
}

// cloudSessionData converts a desktop cloud session into presence data. The
// cloud project/title is not stored locally, so a generic label is used rather
// than attributing the session to the wrong project.
func cloudSessionData(session *cloudSession) *SessionData {
	return &SessionData{
		ProjectName: "Cloud session",
		ModelName:   formatModelName(session.ModelID),
		TotalCost:   session.CostUSD,
		StartTime:   markShown("cloud:" + session.ID),
		IsCloud:     true,
	}
}

// readSessionData chooses the most recently active session. Cloud sessions are
// checked before local sources because a cloud session leaves no transcript
// locally and would otherwise be masked by the last local session.
func readSessionData() *SessionData {
	// Cloud sessions first: they leave no local transcript, so a stale local
	// session would otherwise mask them. The cloud check itself requires the
	// desktop app to be running and the cloud activity to be newer than any
	// local activity.
	if desktopAppRunningFn() {
		if sessions, err := cloudSessionsSource(); err == nil {
			if cloud := activeCloudSession(sessions, relevantLocalActivity(), time.Now()); cloud != nil {
				setSource(sourceCloud)
				return cloudSessionData(cloud)
			}
		}
	}

	// The hooks module is the primary local source, but only while its file is
	// at least as new as the statusline file. A module file left behind by a
	// crash must not mask a newer statusline session. Then JSONL as a last
	// resort.
	moduleFresh := fileNewer(moduleFilePath, dataFilePath)
	var candidate *SessionData
	var source string
	if moduleFresh {
		if candidate = readModuleData(); candidate != nil {
			source = sourceModule
		}
	}
	if candidate == nil {
		if candidate = readStatusLineData(); candidate != nil {
			source = sourceStatusLine
		}
	}
	if candidate == nil && !moduleFresh {
		if candidate = readModuleData(); candidate != nil {
			source = sourceModule
		}
	}
	if candidate != nil {
		// A file that trails a session's transcript by this much was left
		// behind, by a session since closed or idle.
		if time.Since(candidate.LastActivity) > IdleTimeout {
			outdated := candidate.LastActivity.Add(IdleTimeout)
			newer := readTranscriptSession(func(f jsonlSession) bool {
				// A subagent's transcript, in a folder of its own, is not a session
				return f.modTime.After(outdated) && filepath.Dir(filepath.Dir(f.path)) == projectsDir
			})
			if newer != nil {
				return newer
			}
		}
		data, chosenSource := applyFileStickiness(candidate, source)
		setSource(chosenSource)
		return data
	}

	// Fall back to JSONL parsing
	return readTranscriptSession(func(jsonlSession) bool { return true })
}

// readTranscriptSession returns the session of the first wanted transcript, in
// display order, that has usable data: a freshly created or aborted transcript
// must not hide a valid session.
func readTranscriptSession(wanted func(jsonlSession) bool) *SessionData {
	files, err := orderedJSONLSessions()
	if err != nil {
		return nil
	}

	for _, file := range files {
		if !wanted(file) {
			continue
		}
		session := parseJSONLSession(file.path, file.projectPath)
		if session == nil {
			continue
		}

		setSource(sourceJSONL)
		if !nudgeShown {
			nudgeShown = true
			fmt.Println("\n💡 Tip: For accurate token/cost data, update Claude Code (the plugin's hooks module")
			fmt.Println("   needs a recent version) or configure the statusline wrapper.")
			fmt.Println("   See: https://github.com/Jerit3787/cc-discord-presence#statusline-setup")
		}

		// Record which session now holds the presence; use the takeover time
		// when the transcript had no parseable start timestamp.
		takeover := markShown("jl:" + file.path)
		if session.StartTime.IsZero() {
			session.StartTime = takeover
		}
		return session
	}
	return nil
}

func formatPresenceState(session *SessionData) string {
	if session.IsCloud {
		if session.TotalCost > 0 {
			return fmt.Sprintf("%s | cloud | $%.4f", session.ModelName, session.TotalCost)
		}
		return fmt.Sprintf("%s | cloud", session.ModelName)
	}
	// model | context size | cost (left out rather than guessed)
	state := fmt.Sprintf("%s | %s tokens", session.ModelName, formatNumber(session.TotalTokens))
	if session.CostKnown {
		state += fmt.Sprintf(" | $%.4f", session.TotalCost)
	}
	return state
}

// setSource logs when the data source changes after startup.
func setSource(source string) {
	if currentSource != "" && currentSource != source {
		fmt.Printf("📊 Now using %s\n", source)
	}
	currentSource = source
}

// presenceText builds the two activity lines Discord shows.
func presenceText(session *SessionData) (details, state string) {
	verb := "Working on"
	if session.Idle {
		verb = "Idling in"
	}
	details = fmt.Sprintf("%s: %s", verb, session.ProjectName)
	if session.GitBranch != "" {
		details = fmt.Sprintf("%s: %s (%s)", verb, session.ProjectName, session.GitBranch)
	}
	return details, formatPresenceState(session)
}

// refreshPresence shows the current session on Discord, or empties the card
// when there is none. It returns the session shown.
func refreshPresence() *SessionData {
	session := readSessionData()
	if session == nil {
		clearPresence()
		return nil
	}
	if sessionIsIdle(session, time.Now()) {
		// While Claude Code is open in some terminal the card stays, marked
		// idle; otherwise the session crashed or closed without its hook.
		if len(claudeCodeProcesses()) == 0 {
			clearPresence()
			return nil
		}
		session.Idle = true
	}
	updatePresence(session)
	return session
}

// sessionIsIdle decides when nobody is working in the session any more:
// left open but unused, crashed, or closed without its SessionEnd hook.
func sessionIsIdle(session *SessionData, now time.Time) bool {
	if session.LastActivity.IsZero() {
		return false // unknown: don't hide an otherwise valid session
	}
	return now.Sub(session.LastActivity) > IdleTimeout
}

var (
	claudeCodeProcesses = listClaudeCode
	sawClaudeCode       bool
	lastSawClaudeCode   time.Time
)

// claudeCodeGone reports when Claude Code has been closed everywhere, with no
// cloud session active, for ExitGrace. Where neither was ever found (the
// process named differently than expected), it never reports gone; the
// SessionEnd hook stops the daemon there.
func claudeCodeGone(now time.Time) bool {
	if len(claudeCodeProcesses()) > 0 {
		sawClaudeCode, lastSawClaudeCode = true, now
		return false
	}
	// A cloud session runs no local claude process.
	if active, known := cloudSessionState(); active || !known {
		sawClaudeCode = sawClaudeCode || active
		lastSawClaudeCode = now
		return false
	}
	return sawClaudeCode && now.Sub(lastSawClaudeCode) > ExitGrace
}

// exitIfClaudeCodeGone stops the daemon once Claude Code is closed
// everywhere, emptying the card first.
func exitIfClaudeCodeGone() {
	if !claudeCodeGone(time.Now()) {
		return
	}
	fmt.Println("⏹ Claude Code is no longer running, exiting")
	clearPresence()
	removePIDFileIfOurs()
	discordClient.Close()
	os.Exit(0)
}

func clearPresence() {
	if lastPresence == "" {
		return
	}
	if err := discordClient.ClearActivity(); err != nil && !errors.Is(err, discord.ErrNotConnected) {
		fmt.Fprintf(os.Stderr, "Error clearing presence: %v\n", err)
		return
	}
	// Cleared, or nothing to restore once Discord is back
	lastPresence = ""
}

func updatePresence(session *SessionData) {
	details, state := presenceText(session)

	// The data files change often (the hooks module writes after every tool
	// call) and the poll runs every few seconds; only send what Discord
	// would show differently.
	key := details + "\n" + state + "\n" + session.StartTime.String()
	if key == lastPresence {
		return
	}

	if err := discordClient.SetActivity(discord.Activity{
		Details:   details,
		State:     state,
		LargeText: "Clawd Code - Discord Rich Presence for Claude Code",
		StartTime: &session.StartTime,
	}); err != nil && !errors.Is(err, discord.ErrNotConnected) {
		fmt.Fprintf(os.Stderr, "Error updating presence: %v\n", err)
		return
	}
	// Sent, or kept by the client until Discord is back
	lastPresence = key
}

func formatNumber(n int64) string {
	if n >= 999_950 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	} else if n >= 1_000 {
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	}
	return fmt.Sprintf("%d", n)
}

func watchForChanges() {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		fmt.Println("Using polling mode for session tracking")
		pollForChanges()
		return
	}
	defer watcher.Close()

	// Watch the main claude dir (module and statusline data files)
	if err := watcher.Add(claudeDir); err != nil {
		fmt.Println("Using polling mode for session tracking")
		pollForChanges()
		return
	}

	// Also poll as backup (especially important for JSONL which is in subdirs)
	ticker := time.NewTicker(PollInterval)
	defer ticker.Stop()

	for {
		select {
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			// Respond to module and statusline data file changes
			if name := filepath.Base(event.Name); name == filepath.Base(moduleFilePath) || name == filepath.Base(dataFilePath) {
				refreshPresence()
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			fmt.Fprintf(os.Stderr, "Watcher error: %v\n", err)
		case <-ticker.C:
			exitIfClaudeCodeGone()
			// Poll reads from either statusline or JSONL fallback
			refreshPresence()
		}
	}
}

func pollForChanges() {
	ticker := time.NewTicker(PollInterval)
	defer ticker.Stop()

	for range ticker.C {
		exitIfClaudeCodeGone()
		refreshPresence()
	}
}
