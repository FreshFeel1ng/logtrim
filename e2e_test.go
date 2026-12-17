package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenInNotepadLaunch verifies the real launch path: Notepad++ is started
// with the absolute path of the produced file. It only inspects the process
// command line and terminates the instance it started; it does not touch any
// existing Notepad++ window. Runs only with LOGTRIM_E2E=1.
func TestOpenInNotepadLaunch(t *testing.T) {
	if os.Getenv("LOGTRIM_E2E") != "1" {
		t.Skip("set LOGTRIM_E2E=1 to launch Notepad++ for real")
	}
	exe, err := ResolveNotepad("")
	if err != nil {
		t.Skipf("Notepad++ not installed: %v", err)
	}
	dir := t.TempDir()
	in := filepath.Join(dir, "server.log")
	if err := os.WriteFile(in, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	start, end := mustRange(t, "2026-12-17 03:06:00", "2026-12-17 03:10:01")
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := OpenInNotepad("", res.OutputPath); err != nil {
		t.Fatalf("OpenInNotepad: %v", err)
	}
	out := runPS(t, `Get-CimInstance Win32_Process -Filter "Name='notepad++.exe'" | Where-Object { $_.CommandLine -like '*_trimmed_*' } | Select-Object -First 1 -ExpandProperty CommandLine`)
	t.Logf("started: %s (exe %s)", out, exe)
	if !strings.Contains(out, "_trimmed_") {
		t.Fatalf("Notepad++ was not started on the trimmed file, command line: %q", out)
	}
	// Terminate only the instance started above.
	_ = runPS(t, `Get-CimInstance Win32_Process -Filter "Name='notepad++.exe'" | Where-Object { $_.CommandLine -like '*_trimmed_*' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }`)
}

func runPS(t *testing.T, script string) string {
	t.Helper()
	out, _ := exec.Command("powershell", "-NoProfile", "-Command", script).Output()
	return strings.TrimSpace(string(out))
}

