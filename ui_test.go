package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The app starts inside a MyGo native window; this smoke test only checks the
// constructor wiring in a headless tester (no window opened).
func TestViewSmoke(t *testing.T) {
	// Keep config read/write out of the test's way.
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)

	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-smoke.json"))
	tt := uiTester(t, newAppState().view)
	if !tt.HasText("日志时间范围精简") {
		t.Errorf("heading missing, texts: %v", tt.Texts())
	}
	if !tt.HasText("执行精简") {
		t.Errorf("run button missing")
	}
	if !tt.HasText("在原日志文件上直接精简") || !tt.HasText("精简完成后删除原日志文件") {
		t.Errorf("config switches missing")
	}
}

func waitFor(t *testing.T, tt interface{ Frame() }, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if done() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timeout waiting for background trim result")
}

func TestRunButtonEmptyInputShowsError(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)

	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-"+t.Name()+".json"))
	st := newAppState()
	tt := uiTester(t, st.view)
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("请先选择要精简的日志文件") {
		t.Errorf("expected validation message, texts: %v", tt.Texts())
	}
	if st.lastResult.Peek() != nil {
		t.Error("no result should exist")
	}
}

func TestRunButtonEndToEndNewFile(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)

	in := filepath.Join(dir, "server.log")
	if err := os.WriteFile(in, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-"+t.Name()+".json"))
	st := newAppState()
	st.openInNotepad.Set(false)
	st.inPlace.Set(false)
	st.deleteOriginal.Set(false)
	tt := uiTester(t, st.view)

	st.logPath.Set(in)
	st.startText.Set("2026-12-17 03:06:00")
	st.endText.Set("2026-12-17 03:10:01")
	tt.Frame()
	if !tt.HasText("将保留时间在 2026-12-17 03:06:00.000") {
		t.Errorf("range preview missing: %v", tt.Texts())
	}
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return st.lastResult.Peek() != nil || st.failure.Peek() != "" })
	if msg := st.failure.Peek(); msg != "" {
		t.Fatalf("unexpected failure: %s", msg)
	}
	res := st.lastResult.Peek()
	if res == nil || res.KeptLines != 11 || res.RemovedLines != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	tt.Frame()
	if !tt.HasText("精简完成") {
		t.Errorf("success badge missing: %v", tt.Texts())
	}
	if !tt.HasText(res.OutputPath) {
		t.Errorf("output path not shown")
	}
	if !tt.HasText("保留日志行") || !tt.HasText("删去日志行") {
		t.Errorf("stat tiles missing")
	}
	if !pathExists(in) {
		t.Error("original must remain in new-file mode")
	}
	if !pathExists(res.OutputPath) {
		t.Error("new file missing")
	}
	// Persisted config should contain last inputs.
	cfg, _, _ := LoadConfig()
	if cfg.LastLog != in || cfg.LastStart != "2026-12-17 03:06:00" || cfg.LastEnd != "2026-12-17 03:10:01" {
		t.Errorf("last inputs not persisted: %+v", cfg)
	}
}

func TestRunButtonInPlaceAndSwitchVisibility(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)

	in := filepath.Join(dir, "server.log")
	if err := os.WriteFile(in, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-inplace.json"))
	st := newAppState()
	st.inPlace.Set(true)
	tt := uiTester(t, st.view)
	if tt.HasText("精简完成后删除原日志文件") {
		t.Error("delete-original switch should be hidden in in-place mode")
	}
	st.openInNotepad.Set(false)
	st.logPath.Set(in)
	st.startText.Set("2026-12-17 03:06:03,752")
	st.endText.Set("2026-12-17 03:06:03,753")
	tt.Frame()
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// Destructive mode must ask first and not touch the file yet.
	if !tt.HasText("确认在原日志上直接精简") {
		t.Fatalf("confirmation dialog missing; texts: %v", tt.Texts())
	}
	if !strings.Contains(string(mustRead(t, in)), "03:06:00,000") {
		t.Fatal("file was modified before confirmation")
	}
	if err := tt.Click("确认执行"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return st.lastResult.Peek() != nil || st.failure.Peek() != "" })
	if msg := st.failure.Peek(); msg != "" {
		t.Fatalf("unexpected failure: %s", msg)
	}
	res := st.lastResult.Peek()
	if res.OutputPath != in || res.KeptLines != 5 {
		t.Fatalf("unexpected result: %+v", res)
	}
	got, _ := os.ReadFile(in)
	if !strings.Contains(string(got), "03:06:03,752 INFO class com.xxx.") || strings.Contains(string(got), "03:06:00,000") {
		t.Errorf("in-place content wrong:\n%s", got)
	}
	tt.Frame()
	if !tt.HasText("已在原文件上精简") {
		t.Errorf("in-place success badge missing")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCancelConfirmationLeavesFileUntouched(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)

	in := filepath.Join(dir, "server.log")
	if err := os.WriteFile(in, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-"+t.Name()+".json"))
	st := newAppState()
	st.openInNotepad.Set(false)
	st.inPlace.Set(false)
	st.deleteOriginal.Set(true)
	tt := uiTester(t, st.view)
	st.logPath.Set(in)
	st.startText.Set("2026-12-17 03:06:00")
	st.endText.Set("2026-12-17 03:10:01")
	tt.Frame()
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("确认精简后删除原日志文件") {
		t.Fatalf("delete confirmation missing; texts: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if st.running.Peek() || st.lastResult.Peek() != nil {
		t.Error("cancel must not start the run")
	}
	if !pathExists(in) {
		t.Error("original gone after cancel")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "_trimmed_") || strings.HasPrefix(e.Name(), ".logtrim-") {
			t.Errorf("no output should be created on cancel, found %s", e.Name())
		}
	}
}

func TestConfirmDeleteOriginalFlow(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)

	in := filepath.Join(dir, "server.log")
	if err := os.WriteFile(in, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-"+t.Name()+".json"))
	st := newAppState()
	st.openInNotepad.Set(false)
	st.inPlace.Set(false)
	st.deleteOriginal.Set(true)
	tt := uiTester(t, st.view)
	st.logPath.Set(in)
	st.startText.Set("2026-12-17 03:06:03,752")
	st.endText.Set("2026-12-17 03:06:03,753")
	tt.Frame()
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("确认执行"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return st.lastResult.Peek() != nil || st.failure.Peek() != "" })
	if msg := st.failure.Peek(); msg != "" {
		t.Fatalf("unexpected failure: %s", msg)
	}
	res := st.lastResult.Peek()
	if res == nil || !res.OriginalDeleted || pathExists(in) {
		t.Fatalf("original should be deleted: %+v", res)
	}
	if !pathExists(res.OutputPath) {
		t.Fatal("new trimmed file missing")
	}
	tt.Frame()
	if !tt.HasText("完成，原日志已删除") {
		t.Errorf("badge for deleted original missing; texts: %v", tt.Texts())
	}
}

func TestRunButtonInvalidNotepadPathReportsBeforeRunning(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)

	in := filepath.Join(dir, "server.log")
	if err := os.WriteFile(in, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-"+t.Name()+".json"))
	st := newAppState()
	st.openInNotepad.Set(true)
	st.notepadDir.Set(`C:\not\installed\here`)
	st.logPath.Set(in)
	st.startText.Set("2026-12-17 03:06:00")
	st.endText.Set("2026-12-17 03:10:01")
	tt := uiTester(t, st.view)
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("没有找到 notepad++.exe") {
		t.Errorf("expected notepad path error, texts: %v", tt.Texts())
	}
	if st.running.Peek() {
		t.Error("must not start worker with invalid Notepad++ path")
	}
	// No output file must have been produced.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "_trimmed_") {
			t.Errorf("unexpected output %s", e.Name())
		}
	}
}

func TestRunButtonReversedRange(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)
	in := filepath.Join(dir, "server.log")
	_ = os.WriteFile(in, []byte(sampleLog), 0o644)
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-"+t.Name()+".json"))
	st := newAppState()
	st.openInNotepad.Set(false)
	st.logPath.Set(in)
	st.startText.Set("2026-12-17 05:00:00")
	st.endText.Set("2026-12-17 04:00:00")
	tt := uiTester(t, st.view)
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("开始时间不能晚于结束时间") {
		t.Errorf("expected reversed-range error, texts: %v", tt.Texts())
	}
}

func TestPresetRange(t *testing.T) {
	now := time.Date(2026, 12, 17, 15, 4, 5, 0, time.Local)
	from, to := presetRange("now-10m", "now", "date", now)
	if from != "2026-12-17 14:54:05" || to != "2026-12-17 15:04:05" {
		t.Errorf("now-10m preset = %q .. %q", from, to)
	}
	from, to = presetRange("today", "now", "date", now)
	if from != "2026-12-17 00:00:00" || to != "2026-12-17 15:04:05" {
		t.Errorf("today preset = %q .. %q", from, to)
	}
	from, to = presetRange("2026-12-17 03:00:00", "2026-12-17 03:10:00", "date", now)
	if from != "2026-12-17 03:00:00" || to != "2026-12-17 03:10:00" {
		t.Errorf("literal preset = %q .. %q", from, to)
	}
	// Whole-day presets: end = 23:59:59 (the parser then covers the rest of the second).
	from, to = presetRange("yesterday", "yesterday-end", "date", now)
	if from != "2026-12-16 00:00:00" || to != "2026-12-16 23:59:59" {
		t.Errorf("yesterday preset = %q .. %q", from, to)
	}
	from, to = presetRange("today", "today-end", "date", now)
	if from != "2026-12-17 00:00:00" || to != "2026-12-17 23:59:59" {
		t.Errorf("today-all preset = %q .. %q", from, to)
	}
	// "Only this second": both bounds are the same second; the range parser
	// makes it cover .000 to .999999999.
	from, to = presetRange("now", "now", "date", now)
	if from != to || from != "2026-12-17 15:04:05" {
		t.Errorf("this-second preset = %q .. %q", from, to)
	}
	s, e, err := ParseRange(from, to)
	if err != nil || s.Format("15:04:05.000000000") != "15:04:05.000000000" || e.Format("15:04:05.000000000") != "15:04:05.999999999" {
		t.Errorf("this-second range should cover the whole second, got %v .. %v (%v)", s, e, err)
	}
	// Clock presets return HH:MM:SS only.
	from, to = presetRange("now-1h", "now", "clock", now)
	if from != "14:04:05" || to != "15:04:05" {
		t.Errorf("clock now-1h preset = %q .. %q", from, to)
	}
	from, to = presetRange("hour-start", "hour-end", "clock", now)
	if from != "15:00:00" || to != "15:59:59" {
		t.Errorf("clock hour preset = %q .. %q", from, to)
	}
}

func TestHumanBytes(t *testing.T) {
	cases := map[int64]string{512: "512 B", 2048: "2.00 KB", 5 << 20: "5.00 MB"}
	for in, want := range cases {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%d)=%q want %q", in, got, want)
		}
	}
}

func TestNotepadResolutionOnThisMachine(t *testing.T) {
	exe, err := ResolveNotepad("")
	if err != nil {
		t.Skipf("Notepad++ not installed on this machine: %v", err)
	}
	if filepath.Base(exe) != "notepad++.exe" {
		t.Errorf("unexpected exe %s", exe)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Errorf("resolved exe missing: %v", err)
	}
	t.Logf("detected Notepad++ at %s", exe)
	if _, err := ResolveNotepad(`C:\definitely\not\here`); err == nil {
		t.Error("bad explicit path should be reported")
	}
}

func TestConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)

	cfg, path, err := LoadConfig()
	if err != nil {
		t.Fatalf("default load: %v", err)
	}
	if cfg.InPlace || cfg.DeleteOriginal || !cfg.OpenInNotepad {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	dark := true
	cfg = Config{NotepadDir: `F:\Notepad++`, InPlace: true, DeleteOriginal: true, OpenInNotepad: false, LastLog: `D:\logs\a.log`, Dark: &dark}
	if _, err := SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "config.json" {
		t.Errorf("config path: %s", path)
	}
	got, _, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.NotepadDir != cfg.NotepadDir || !got.InPlace || !got.DeleteOriginal || got.OpenInNotepad || got.LastLog != cfg.LastLog || got.Dark == nil || !*got.Dark {
		t.Errorf("round trip mismatch: %+v", got)
	}
	// Corrupt config must not crash; defaults are used.
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, _, err = LoadConfig()
	if err == nil {
		t.Error("expected a warning for broken config")
	}
	if got.InPlace || got.DeleteOriginal {
		t.Errorf("broken config should fall back to defaults: %+v", got)
	}
}
