package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Editor modes: which program opens the trimmed log.
const (
	EditorNotepad = "notepad" // Notepad++ (auto-detected or user located)
	EditorSystem  = "system"  // Windows default association for the file type
	EditorCustom  = "custom"  // any program the user configured
)

// Config is what the user can configure. It is stored as JSON next to the exe
// (or in %APPDATA%\LogTrim when the exe directory is read-only).
type Config struct {
	// NotepadDir is the directory containing notepad++.exe. May be empty for auto-detect.
	NotepadDir string `json:"notepadDir"`
	// EditorMode selects the program used to open the trimmed file: "notepad", "system" or "custom".
	EditorMode string `json:"editorMode,omitempty"`
	// EditorExe / EditorArgs configure the "custom" mode. EditorArgs may be
	// empty; {file} is replaced by the result path, otherwise it is appended.
	EditorExe  string `json:"editorExe,omitempty"`
	EditorArgs string `json:"editorArgs,omitempty"`
	// InPlace: trim the original log in place instead of creating a new file.
	InPlace bool `json:"inPlace"`
	// DeleteOriginal: new-file mode only, delete the source log after success.
	DeleteOriginal bool `json:"deleteOriginal"`
	// OpenInNotepad: launch the configured editor on the produced file after success.
	OpenInNotepad bool `json:"openInNotepad"`
	// TimeFormat is the log timestamp layout: "" or "auto" means detect automatically.
	TimeFormat    string `json:"timeFormat,omitempty"`
	LastLog       string `json:"lastLog,omitempty"`
	LastStart     string `json:"lastStart,omitempty"`
	LastEnd       string `json:"lastEnd,omitempty"`
	LastStartTime string `json:"lastStartTime,omitempty"` // clock-only range for time-only logs
	LastEndTime   string `json:"lastEndTime,omitempty"`
	Dark          *bool  `json:"dark,omitempty"`
}

// DefaultConfig returns the out-of-the-box settings.
func DefaultConfig() Config {
	return Config{InPlace: false, DeleteOriginal: false, OpenInNotepad: true, EditorMode: EditorNotepad, TimeFormat: "auto"}
}

// EffectiveEditorMode normalises the configured editor mode, defaulting to Notepad++.
func EffectiveEditorMode(cfg Config) string {
	switch strings.ToLower(strings.TrimSpace(cfg.EditorMode)) {
	case EditorSystem:
		return EditorSystem
	case EditorCustom:
		return EditorCustom
	default:
		return EditorNotepad
	}
}

// ConfigPath returns the location the config is read from and written to.
// The LOGTRIM_CONFIG environment variable overrides it (used by tests and for
// portable/custom setups).
func ConfigPath() string {
	if p := strings.TrimSpace(os.Getenv("LOGTRIM_CONFIG")); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		p := filepath.Join(dir, "config.json")
		if canWriteDir(dir) {
			return p
		}
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "LogTrim")
	_ = os.MkdirAll(dir, 0o755)
	return filepath.Join(dir, "config.json")
}

func canWriteDir(dir string) bool {
	f, err := os.CreateTemp(dir, ".logtrim-w-*.tmp")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}

// LoadConfig reads the config file; a missing or broken file yields defaults.
func LoadConfig() (Config, string, error) {
	cfg := DefaultConfig()
	path := ConfigPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, path, nil
		}
		return cfg, path, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return cfg, path, nil
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultConfig(), path, fmt.Errorf("配置文件格式错误，已使用默认设置：%v", err)
	}
	if strings.TrimSpace(cfg.EditorMode) == "" {
		cfg.EditorMode = EditorNotepad
	}
	if strings.TrimSpace(cfg.TimeFormat) == "" {
		cfg.TimeFormat = "auto"
	}
	return cfg, path, nil
}

// SaveConfig writes the config atomically (temp file + rename).
func SaveConfig(cfg Config) (string, error) {
	path := ConfigPath()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return path, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return path, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return path, err
	}
	return path, nil
}

var configMu sync.Mutex

// UpdateConfig applies fn to the stored config under a lock.
func UpdateConfig(fn func(*Config)) (Config, string, error) {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, path, _ := LoadConfig()
	fn(&cfg)
	_, err := SaveConfig(cfg)
	return cfg, path, err
}

// ---------------------------------------------------------------------------
// Notepad++ discovery
// ---------------------------------------------------------------------------

// ResolveNotepad finds notepad++.exe. An explicit path (directory or exe) wins;
// otherwise registry / well-known install locations / PATH are probed.
func ResolveNotepad(userPath string) (string, error) {
	userPath = strings.TrimSpace(strings.Trim(userPath, `"`))
	userPath = os.ExpandEnv(userPath)
	if userPath != "" {
		if exe, ok := exeFromPath(userPath); ok {
			return exe, nil
		}
		return "", fmt.Errorf("在 \"%s\" 中没有找到 notepad++.exe，请检查 Notepad++ 所在位置", userPath)
	}
	for _, c := range detectCandidates() {
		if exe, ok := exeFromPath(c); ok {
			return exe, nil
		}
	}
	return "", errors.New("未自动找到 notepad++.exe，请点击“浏览”选择 Notepad++ 所在位置，或改用其他编辑工具")
}

func exeFromPath(p string) (string, bool) {
	info, err := os.Stat(p)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		cand := filepath.Join(p, "notepad++.exe")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, true
		}
		return "", false
	}
	if strings.EqualFold(filepath.Base(p), "notepad++.exe") {
		return p, true
	}
	return "", false
}

// detectCandidates lists places where Notepad++ is commonly installed, in
// priority order. Registry lookups live in the Windows-specific file.
func detectCandidates() []string {
	var out []string
	out = append(out, registryNotepadCandidates()...)
	seen := map[string]bool{}
	var uniq []string
	add := func(p string) {
		if p == "" || seen[strings.ToLower(p)] {
			return
		}
		seen[strings.ToLower(p)] = true
		uniq = append(uniq, p)
	}
	for _, p := range out {
		add(p)
	}
	if p := os.Getenv("ProgramFiles"); p != "" {
		add(filepath.Join(p, "Notepad++"))
	}
	if p := os.Getenv("ProgramFiles(x86)"); p != "" {
		add(filepath.Join(p, "Notepad++"))
	}
	if p := os.Getenv("LOCALAPPDATA"); p != "" {
		add(filepath.Join(p, "Programs", "Notepad++"))
	}
	if exe, err := exec.LookPath("notepad++.exe"); err == nil {
		add(filepath.Dir(exe))
	}
	return uniq
}

// EffectiveNotepadDir is what the UI shows in the text box, never empty when
// Notepad++ can be found.
func EffectiveNotepadDir(cfg Config) string {
	if strings.TrimSpace(cfg.NotepadDir) != "" {
		return cfg.NotepadDir
	}
	if exe, err := ResolveNotepad(""); err == nil {
		return exe
	}
	return ""
}

// ---------------------------------------------------------------------------
// Custom editor
// ---------------------------------------------------------------------------

// ResolveCustomExe validates a user configured program path. A bare command
// name is looked up on PATH; environment variables and surrounding quotes are
// accepted; a folder is rejected with a hint to pick the executable itself.
func ResolveCustomExe(raw string) (string, error) {
	p := strings.TrimSpace(strings.Trim(raw, `"`))
	p = os.ExpandEnv(p)
	if p == "" {
		return "", errors.New("尚未配置自定义编辑工具，请点“浏览…”选择要使用的程序（.exe）")
	}
	if info, err := os.Stat(p); err == nil {
		if info.IsDir() {
			return "", fmt.Errorf("\"%s\" 是文件夹，请选择具体的程序文件（例如 code.exe、idea64.exe）", p)
		}
		return p, nil
	}
	// A bare name such as "code" may live on PATH.
	if !strings.ContainsAny(p, `\/:`) {
		if exe, err := exec.LookPath(p); err == nil {
			return exe, nil
		}
	}
	return "", fmt.Errorf("找不到自定义编辑工具：%s，请检查路径是否正确", p)
}

// splitEditorArgs splits the argument template on whitespace, honouring
// double quotes like a Windows command line would.
func splitEditorArgs(s string) []string {
	var args []string
	var cur strings.Builder
	inQuote := false
	has := false
	for _, r := range s {
		switch {
		case r == '"':
			inQuote = !inQuote
			has = true
		case (r == ' ' || r == '\t') && !inQuote:
			if has {
				args = append(args, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if has {
		args = append(args, cur.String())
	}
	return args
}

// BuildEditorArgs expands the argument template for a file path. {file} is
// replaced by the path (inside the same token); when the template has no
// {file} placeholder the path is appended as the last argument.
func BuildEditorArgs(template, filePath string) []string {
	parts := splitEditorArgs(template)
	if len(parts) == 0 {
		return []string{filePath}
	}
	replaced := false
	for i, a := range parts {
		if strings.Contains(a, "{file}") {
			parts[i] = strings.ReplaceAll(a, "{file}", filePath)
			replaced = true
		}
	}
	if !replaced {
		parts = append(parts, filePath)
	}
	return parts
}

// ResolveEditor returns the executable for the given editor mode.
func ResolveEditor(mode, notepadDir, editorExe string) (string, error) {
	switch mode {
	case EditorSystem:
		return "", nil // handled by the shell open
	case EditorCustom:
		return ResolveCustomExe(editorExe)
	default:
		return ResolveNotepad(notepadDir)
	}
}

// OpenWithEditor opens filePath with the configured program without waiting.
//
//	notepad -> notepad++.exe <file>
//	system  -> the Windows file association of the result file
//	custom  -> editorExe with the configured argument template
func OpenWithEditor(mode, notepadDir, editorExe, editorArgs, filePath string) error {
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(abs); err != nil {
		return fmt.Errorf("要打开的文件不存在：%v", err)
	}
	if mode == EditorSystem {
		if err := openWithSystem(abs); err != nil {
			return fmt.Errorf("调用系统默认程序打开失败：%v", err)
		}
		return nil
	}
	exe, err := ResolveEditor(mode, notepadDir, editorExe)
	if err != nil {
		return err
	}
	args := []string{abs}
	if mode == EditorCustom {
		args = BuildEditorArgs(editorArgs, abs)
	}
	cmd := exec.Command(exe, args...)
	if dir := filepath.Dir(exe); dir != "" {
		cmd.Dir = dir // many editors expect their own folder as working directory
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 %s 失败：%v", filepath.Base(exe), err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// OpenInNotepad starts Notepad++ on the given file without waiting for it to exit.
func OpenInNotepad(notepadPath, filePath string) error {
	return OpenWithEditor(EditorNotepad, notepadPath, "", "", filePath)
}

// EditorLabel returns a short display name for the given mode / executable.
func EditorLabel(mode, notepadDir, editorExe string) string {
	switch mode {
	case EditorSystem:
		return "系统默认程序"
	case EditorCustom:
		name := editorExe
		if exe, err := ResolveCustomExe(editorExe); err == nil {
			name = exe
		}
		return filepath.Base(name)
	default:
		if exe, err := ResolveNotepad(notepadDir); err == nil {
			return filepath.Base(exe)
		}
		return "Notepad++"
	}
}
