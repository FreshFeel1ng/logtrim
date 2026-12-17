package main

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Development helper: run with LOGTRIM_SHOTS=<dir> to dump rendered frames.
func shotSetup(t *testing.T) (outDir, work string, save func(tt *ui.Tester, name string)) {
	t.Helper()
	outDir = os.Getenv("LOGTRIM_SHOTS")
	if outDir == "" {
		t.Skip("LOGTRIM_SHOTS not set")
	}
	work = t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(orig) })
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(work, "config.json"))
	save = func(tt *ui.Tester, name string) {
		f, err := os.Create(filepath.Join(outDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	return
}

func TestRenderScreenshots(t *testing.T) {
	_, work, save := shotSetup(t)
	in := filepath.Join(work, "server.log")
	if err := os.WriteFile(in, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newAppState()
	st.openInNotepad.Set(false)
	st.logPath.Set(in)
	st.startText.Set("2026-12-17 03:06:00")
	st.endText.Set("2026-12-17 03:10:01")
	st.refreshDetection()
	tt := ui.NewTester(st.view, 1060, 900)
	tt.Advance(300 * 1e6)
	save(tt, "01-filled.png")

	st.scroll.ScrollTo(0, 380)
	tt.Advance(100 * 1e6)
	save(tt, "02-settings-notepad.png")

	// Custom editor mode with a recorded value.
	st.editorMode.Set(EditorCustom)
	st.editorExe.Set(`C:\Program Files\Microsoft VS Code\Code.exe`)
	st.editorArgs.Set(`--goto {file}`)
	tt.Advance(300 * 1e6)
	st.scroll.ScrollTo(0, 520)
	tt.Advance(100 * 1e6)
	save(tt, "03-settings-custom.png")

	st.scroll.ScrollTo(0, 0)
	tt.Advance(100 * 1e6)
	if err := tt.Click("执行精简"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300 && st.lastResult.Peek() == nil && st.failure.Peek() == ""; i++ {
		tt.Frame()
	}
	tt.Advance(300 * 1e6)
	st.scroll.ScrollTo(0, 100000)
	tt.Advance(300 * 1e6)
	save(tt, "04-result-bottom.png")
}

func TestRenderTimeOnly(t *testing.T) {
	_, work, save := shotSetup(t)
	in := filepath.Join(work, "clock.log")
	content := "03:05:59,000 old\n03:06:03,752 keep\n03:10:00,500 keep\n03:20:00,000 new\n"
	if err := os.WriteFile(in, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newAppState()
	st.openInNotepad.Set(false)
	st.logPath.Set(in)
	st.refreshDetection()
	tt := ui.NewTester(st.view, 1060, 900)
	tt.Advance(300 * 1e6)
	save(tt, "05-timeonly.png")
}

func TestRenderDarkScreenshot(t *testing.T) {
	_, work, save := shotSetup(t)
	in := filepath.Join(work, "server.log")
	if err := os.WriteFile(in, []byte(sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newAppState()
	st.openInNotepad.Set(false)
	st.logPath.Set(in)
	st.startText.Set("2026-12-17 03:06:00")
	st.endText.Set("2026-12-17 03:10:01")
	st.refreshDetection()
	tt := ui.NewTesterWith(st.view, 1060, 900, ui.TesterOptions{Dark: true})
	tt.Advance(300 * 1e6)
	save(tt, "06-dark.png")
}
