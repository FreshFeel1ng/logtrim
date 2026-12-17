package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuildEditorArgs(t *testing.T) {
	file := `D:\logs\out file.log`
	cases := []struct {
		template string
		want     []string
	}{
		{"", []string{file}},
		{"   ", []string{file}},
		{"-n", []string{"-n", file}},
		{"-n {file}", []string{"-n", file}},
		{"--line 10 {file}", []string{"--line", "10", file}},
		{`"--some flag" {file}`, []string{"--some flag", file}},
		{`-a="{file}"`, []string{"-a=" + file}},
		{"-R\t{file}", []string{"-R", file}},
	}
	for _, c := range cases {
		if got := BuildEditorArgs(c.template, file); !reflect.DeepEqual(got, c.want) {
			t.Errorf("BuildEditorArgs(%q) = %#v, want %#v", c.template, got, c.want)
		}
	}
}

func TestResolveCustomExe(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "myeditor.exe")
	if err := os.WriteFile(fake, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveCustomExe(`"` + fake + `"`); err != nil || got != fake {
		t.Errorf("quoted exe path: %v %q", err, got)
	}
	if _, err := ResolveCustomExe(dir); err == nil || !strings.Contains(err.Error(), "文件夹") {
		t.Errorf("directory should be rejected with hint, got %v", err)
	}
	if _, err := ResolveCustomExe(""); err == nil {
		t.Error("empty path should be rejected")
	}
	if _, err := ResolveCustomExe(`C:\no\such\editor.exe`); err == nil {
		t.Error("missing exe should be rejected")
	}
	if exe, err := ResolveCustomExe("notepad.exe"); err != nil || !strings.HasSuffix(strings.ToLower(exe), "notepad.exe") {
		t.Errorf("bare command on PATH should resolve: %v %q", err, exe)
	}
}

func TestOpenWithEditorValidation(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "out.log")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := OpenWithEditor(EditorCustom, "", "", "", f); err == nil {
		t.Error("custom mode without exe must fail with a clear error")
	}
	if err := OpenWithEditor(EditorNotepad, `C:\nowhere`, "", "", f); err == nil {
		t.Error("notepad mode with bad dir must fail")
	}
	if err := OpenWithEditor(EditorCustom, "", "", "", filepath.Join(dir, "missing.log")); err == nil {
		t.Error("missing result file must fail before launching anything")
	}
	if _, err := ResolveEditor(EditorSystem, "", ""); err != nil {
		t.Errorf("system mode needs no executable: %v", err)
	}
}

func TestEditorRoundTripInConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOGTRIM_CONFIG", filepath.Join(dir, "config.json"))
	cfg := DefaultConfig()
	if cfg.EditorMode != EditorNotepad || cfg.TimeFormat != "auto" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	cfg.EditorMode = EditorCustom
	cfg.EditorExe = `D:\Tools\code.exe`
	cfg.EditorArgs = `--goto {file}`
	cfg.TimeFormat = "clf"
	cfg.LastStartTime = "03:00:00"
	cfg.LastEndTime = "03:10:00"
	if _, err := SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	got, _, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.EditorMode != EditorCustom || got.EditorExe != cfg.EditorExe || got.EditorArgs != cfg.EditorArgs || got.TimeFormat != "clf" || got.LastStartTime != "03:00:00" || got.LastEndTime != "03:10:00" {
		t.Errorf("round trip lost fields: %+v", got)
	}
	// A config written by v1.0.0 (no editorMode / timeFormat) must keep working.
	legacy := `{"notepadDir":"F:\\Notepad++","inPlace":false,"deleteOriginal":false,"openInNotepad":true,"lastLog":"D:\\a.log"}`
	if err := os.WriteFile(ConfigPath(), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	got, _, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.EditorMode != EditorNotepad || got.TimeFormat != "auto" || got.NotepadDir != `F:\Notepad++` || !got.OpenInNotepad {
		t.Errorf("legacy config not upgraded cleanly: %+v", got)
	}
}

func TestEditorLabel(t *testing.T) {
	if l := EditorLabel(EditorSystem, "", ""); l != "系统默认程序" {
		t.Errorf("system label: %q", l)
	}
	if l := EditorLabel(EditorCustom, "", `C:\No\Such\MyEditor.exe`); l != "MyEditor.exe" {
		t.Errorf("custom label: %q", l)
	}
	if l := EditorLabel(EditorNotepad, `C:\No\Such`, ""); l != "Notepad++" {
		t.Errorf("fallback notepad label: %q", l)
	}
}
