package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// desktopAppRunningFn is a variable so tests can control the app check.
var desktopAppRunningFn = desktopAppRunning

// desktopAppRunning reports whether the Claude desktop app process is running.
// Cloud session data is only meaningful while the app is open; otherwise the
// last cloud record could keep a stale presence alive for hours.
func desktopAppRunning() bool {
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.Command("pgrep", "-x", "Claude").Output()
		return err == nil && strings.TrimSpace(string(out)) != ""
	case "windows":
		out, err := exec.Command("tasklist", "/FI", "IMAGENAME eq Claude.exe", "/NH").Output()
		return err == nil && strings.Contains(strings.ToLower(string(out)), "claude.exe")
	default:
		out, err := exec.Command("pgrep", "-x", "claude").Output()
		return err == nil && strings.TrimSpace(string(out)) != ""
	}
}

// relevantLocalActivity returns the local activity that should suppress a
// cloud session. A file left by a session that is over must not hide a live
// cloud session, so it only counts while Claude Code runs.
func relevantLocalActivity() time.Time {
	if len(claudeCodeProcesses()) > 0 {
		return latestLocalActivity()
	}
	return time.Time{}
}

// cloudSessionState reports whether a cloud session is active and whether that
// answer is known. A database read error is "unknown", which keeps the daemon
// alive rather than falsely concluding that no session exists.
func cloudSessionState() (active, known bool) {
	if !desktopAppRunningFn() {
		return false, true
	}
	sessions, err := cloudSessionsSource()
	if err != nil {
		return false, false
	}
	return activeCloudSession(sessions, relevantLocalActivity(), time.Now()) != nil, true
}

// removePIDFileIfOurs removes the daemon PID file only when it names this
// process, so an idle exit does not leave a stale PID behind.
func removePIDFileIfOurs() {
	path := filepath.Join(claudeDir, "discord-presence.pid")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid != os.Getpid() {
		return
	}
	_ = os.Remove(path)
}
