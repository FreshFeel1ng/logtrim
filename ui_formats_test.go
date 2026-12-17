package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseClockPoint(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
		prec timePrecision
	}{
		{"03:00", "03:00:00,000", precMinute},
		{"03:00:00", "03:00:00,000", precSecond},
		{"3:05:09", "03:05:09,000", precSecond},
		{"03:06:03,752", "03:06:03,752", precNano},
		{"03:06:03.7", "03:06:03,700", precNano},
		{"2026-12-17 03:06:03", "03:06:03,000", precSecond},
	} {
		got, prec, err := parseClockPoint(c.in)
		if err != nil || got.Format("15:04:05,000") != c.want || prec != c.prec {
			t.Errorf("parseClockPoint(%q) = %s %d %v, want %s %d", c.in, got.Format("15:04:05,000"), prec, err, c.want, c.prec)
		}
	}
	for _, bad := range []string{"", "25:00", "03:60", "03:00:60", "abc", "03:00:00,xyz"} {
		if _, _, err := parseClockPoint(bad); err == nil {
			t.Errorf("parseClockPoint(%q) should fail", bad)
		}
	}
}

func TestParseClockRange(t *testing.T) {
	s, e, err := parseClockRange("03:00", "04:30")
	if err != nil {
		t.Fatal(err)
	}
	if formatClockNS(clockNanos(s)) != "03:00:00.000" || formatClockNS(clockNanos(e)) != "04:30:59.999" {
		t.Errorf("range wrong: %s .. %s", formatClockNS(clockNanos(s)), formatClockNS(clockNanos(e)))
	}
	if _, _, err := parseClockRange("", "04:00"); err == nil {
		t.Error("empty start must fail")
	}
	if _, _, err := parseClockRange("04:00", "x"); err == nil {
		t.Error("bad end must fail")
	}
}

// A time-only log: the file picker's detection switches the form to clock mode.
func TestUIFormatDetectionSwitchesToClockInputs(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-clock.json"))

	logFile := filepath.Join(dir, "app-clock.log")
	content := "03:05:59,000 old\n03:06:03,752 keep me\n03:10:00,500 keep too\n03:20:00,000 new\n"
	if err := os.WriteFile(logFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newAppState()
	st.openInNotepad.Set(false)
	tt := uiTester(t, st.view)
	// Initially dated inputs are shown.
	if !tt.HasText("开始时间（包含）") {
		t.Errorf("dated start field missing initially")
	}
	st.logPath.Set(logFile)
	st.refreshDetection()
	tt.Frame()
	if !st.timeOnly.Peek() {
		t.Fatalf("time-only log not detected: %s", st.detectedInfo.Peek())
	}
	if !tt.HasText("开始时间（时:分[:秒]，包含）") {
		t.Errorf("clock start field missing after detection; detected=%q", st.detectedInfo.Peek())
	}
	if !tt.HasText("已识别为“仅时间、无日期”的日志") {
		t.Errorf("hint missing: %v", tt.Texts())
	}
	st.clockStart.Set("03:06:00")
	st.clockEnd.Set("03:10:00")
	tt.Frame()
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return st.lastResult.Peek() != nil || st.failure.Peek() != "" })
	if msg := st.failure.Peek(); msg != "" {
		t.Fatalf("unexpected failure: %s", msg)
	}
	res := st.lastResult.Peek()
	if !res.TimeOnly || res.KeptLines != 2 || res.RemovedLines != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	tt.Frame()
	if !tt.HasText("03:06:03.752") || !tt.HasText("03:10:00.500") {
		t.Errorf("boundary times missing from result card: %v", tt.Texts())
	}
	if !tt.HasText("仅时间") {
		t.Errorf("format info missing from result card")
	}
}

// Choosing the editor mode in the UI persists it and updates labels.
func TestUIEditorModeSelection(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-editor.json"))

	st := newAppState()
	st.openInNotepad.Set(false)
	tt := uiTester(t, st.view)
	tt.Frame()
	if !tt.HasText("Notepad++ 所在位置") {
		t.Errorf("notepad config field missing in default mode")
	}
	if tt.HasText("自定义编辑工具程序") {
		t.Errorf("custom editor fields should be hidden in notepad mode")
	}

	// Programmatically switch to the custom mode as the Select would.
	st.editorMode.Set(EditorCustom)
	tt.Frame()
	if !tt.HasText("自定义编辑工具程序") || !tt.HasText("启动参数（可选）") {
		t.Errorf("custom editor fields missing; texts: %v", tt.Texts())
	}
	if tt.HasText("Notepad++ 所在位置") {
		t.Errorf("notepad field should be hidden in custom mode")
	}
	st.editorExe.Set(`C:\No\Such\Editor.exe`)
	tt.Frame()
	if !tt.HasText("找不到自定义编辑工具") {
		t.Errorf("invalid custom exe hint missing")
	}

	// An invalid editor path must block the run with a clear message.
	in := filepath.Join(dir, "server.log")
	if err := os.WriteFile(in, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	st.openInNotepad.Set(true)
	st.logPath.Set(in)
	st.startText.Set("2026-12-17 03:06:00")
	st.endText.Set("2026-12-17 03:10:01")
	st.persist()
	tt.Frame()
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("找不到自定义编辑工具") {
		t.Errorf("expected error mentioning the custom editor, texts: %v", tt.Texts())
	}
	if st.running.Peek() || st.lastResult.Peek() != nil {
		t.Error("must not run with an invalid editor configuration")
	}
	// Persisted config should carry the custom mode now.
	cfg, _, _ := LoadConfig()
	if cfg.EditorMode != EditorCustom || cfg.EditorExe != `C:\No\Such\Editor.exe` {
		t.Errorf("editor choice not persisted: %+v", cfg)
	}

	// Switch to "system default": no exe needed, the run is allowed.
	st.editorExe.Set("")
	st.editorMode.Set(EditorSystem)
	st.openInNotepad.Set(false)
	tt.Frame()
	if !tt.HasText("将使用 Windows 对结果文件") {
		t.Errorf("system mode hint missing")
	}
	if tt.HasText("自定义编辑工具程序") || tt.HasText("Notepad++ 所在位置") {
		t.Errorf("other modes' fields should be hidden in system mode")
	}
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return st.lastResult.Peek() != nil || st.failure.Peek() != "" })
	if st.failure.Peek() != "" {
		t.Fatalf("system-mode run failed: %s", st.failure.Peek())
	}
}

// Picking the format manually from the dropdown overrides detection.
func TestUIFormatChoicePersistsAndOverrides(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(orig)
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "cfg-fmt.json"))

	st := newAppState()
	st.openInNotepad.Set(false)
	tt := uiTester(t, st.view)
	tt.Frame()
	if !tt.HasText("日志时间格式") || !tt.HasText("自动识别（推荐）") {
		t.Errorf("format selector missing")
	}
	if got := formatOptions(); len(got) != 1+len(logFormats) {
		t.Errorf("format options = %v", got)
	}
	for _, f := range SupportedFormats() {
		if f.ID == "" || f.Name == "" || f.Example == "" || f.parse == nil {
			t.Errorf("incomplete format entry: %+v", f)
		}
		if formatOptionName(f.ID) != f.Name {
			t.Errorf("option name mismatch for %s", f.ID)
		}
	}
	logFile := filepath.Join(dir, "app.log")
	if err := os.WriteFile(logFile, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	st.logPath.Set(logFile)
	st.refreshDetection()
	tt.Frame()
	if st.timeOnly.Peek() || !strings.Contains(st.detectedInfo.Peek(), "通用日期时间") {
		t.Errorf("auto detection info wrong: %q timeOnly=%v", st.detectedInfo.Peek(), st.timeOnly.Peek())
	}
	// Force an incompatible format through the same handler the dropdown uses.
	st.formatChoice.Set("tomcat")
	st.onFormatChosen()
	tt.Frame()
	if !strings.Contains(st.detectedInfo.Peek(), "指定格式") {
		t.Errorf("manual choice info missing: %q", st.detectedInfo.Peek())
	}
	cfg, _, _ := LoadConfig()
	if cfg.TimeFormat != "tomcat" {
		t.Errorf("format choice not persisted: %+v", cfg.TimeFormat)
	}
	st.startText.Set("2026-12-17 03:06:00")
	st.endText.Set("2026-12-17 03:10:01")
	tt.Frame()
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return !st.running.Peek() })
	tt.Frame()
	if !tt.HasText("未在日志行首识别到符合") {
		t.Errorf("expected clear mismatch error, texts: %v", tt.Texts())
	}
	if st.lastResult.Peek() != nil {
		t.Error("no result should exist on format mismatch")
	}
	// Back to auto: works again.
	st.formatChoice.Set("auto")
	st.onFormatChosen()
	tt.Frame()
	// The error alert above the form pushed the run button down; scroll to it.
	st.scroll.ScrollTo(0, 500)
	tt.Advance(100 * 1e6)
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return st.lastResult.Peek() != nil || st.failure.Peek() != "" })
	if st.failure.Peek() != "" {
		t.Fatalf("auto run failed: %s", st.failure.Peek())
	}
	if res := st.lastResult.Peek(); res.FormatID != "iso" || !res.FormatDetected {
		t.Errorf("auto format result wrong: %+v", res)
	}
	tt.Frame()
	if !tt.HasText("自动识别）") && !tt.HasText("通用日期时间（ISO / Logback / Spring / nginx error）（自动识别）") {
		// Text may wrap; the KeyValue label#value is one string.
		if !tt.HasText("识别的日志时间格式") {
			t.Errorf("format row missing in result card")
		}
	}
}
