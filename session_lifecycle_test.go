package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCloudSessionStateRequiresDesktopApp(t *testing.T) {
	origDesktop := desktopAppRunningFn
	origClouds := cloudSessionsSource
	origProjects, origData, origModule := projectsDir, dataFilePath, moduleFilePath
	defer func() {
		desktopAppRunningFn = origDesktop
		cloudSessionsSource = origClouds
		projectsDir, dataFilePath, moduleFilePath = origProjects, origData, origModule
	}()

	dir := t.TempDir()
	projectsDir = dir
	dataFilePath = filepath.Join(dir, "missing-data.json")
	moduleFilePath = filepath.Join(dir, "missing-module.json")
	cloudSessionsSource = func() ([]cloudSession, error) {
		return []cloudSession{{ID: "session_01a", LastActive: time.Now()}}, nil
	}

	desktopAppRunningFn = func() bool { return false }
	if active, known := cloudSessionState(); active || !known {
		t.Errorf("cloudSessionState() with app closed = (%v, %v), want (false, true)", active, known)
	}

	desktopAppRunningFn = func() bool { return true }
	if active, known := cloudSessionState(); !active || !known {
		t.Errorf("cloudSessionState() with app open = (%v, %v), want (true, true)", active, known)
	}
}

func TestCloudSessionStateUnknownOnReadError(t *testing.T) {
	origDesktop := desktopAppRunningFn
	origClouds := cloudSessionsSource
	defer func() {
		desktopAppRunningFn = origDesktop
		cloudSessionsSource = origClouds
	}()

	desktopAppRunningFn = func() bool { return true }
	cloudSessionsSource = func() ([]cloudSession, error) {
		return nil, os.ErrPermission
	}

	if active, known := cloudSessionState(); active || known {
		t.Errorf("cloudSessionState() on read error = (%v, %v), want (false, false)", active, known)
	}
}
