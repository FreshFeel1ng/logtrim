package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Cyenoch/mygoicons/lucide"
	kit "github.com/Cyenoch/mygoui"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ---------------------------------------------------------------------------
// Application state
// ---------------------------------------------------------------------------

type appState struct {
	appearance *kit.Appearance

	// Configuration (persisted to config.json)
	defNotepadDir  string // auto-detected or last saved, shown as effective value
	notepadDir     *ui.Signal[string]
	editorMode     *ui.Signal[string] // notepad | system | custom
	editorExe      *ui.Signal[string]
	editorArgs     *ui.Signal[string]
	inPlace        *ui.Signal[bool]
	deleteOriginal *ui.Signal[bool]
	openInNotepad  *ui.Signal[bool]
	configPath     string
	configNote     *ui.Signal[string]

	// Inputs
	logPath   *ui.Signal[string]
	startText *ui.Signal[string]
	endText   *ui.Signal[string]
	fileHint  *ui.Signal[string] // last picked file's quick info

	// Time format handling
	formatChoice   *ui.Signal[string] // "auto" or a logFormats ID
	detectedInfo   *ui.Signal[string] // human line about auto-detection
	timeOnly       *ui.Signal[bool]   // detected/selected format carries no date
	clockStart     *ui.Signal[string] // clock-only bounds for time-only logs
	clockEnd       *ui.Signal[string]

	// Running state
	running    *ui.Signal[bool]
	dismissed  *ui.Signal[bool]
	progress   *ui.Signal[float64] // 0..1
	stage      *ui.Signal[string]  // live stage line
	lastResult *ui.Signal[*TrimResult]
	failure    *ui.Signal[string]
	notice     *ui.Signal[string] // transient info shown in panel

	// Which part of the form to focus from an error
	badPath  *ui.Signal[bool]
	badStart *ui.Signal[bool]
	badEnd   *ui.Signal[bool]

	// Page scroll state and confirmation dialog for destructive modes
	scroll         *ui.ScrollState
	confirm        *ui.Signal[bool]
	confirmTitle   *ui.Signal[string]
	confirmMessage *ui.Signal[string]
}

var reClockPoint = regexp.MustCompile(`^(\d{1,2}):(\d{2})(?::(\d{2})(?:[.,](\d{1,9}))?)?$`)

// parseClockPoint parses a clock-only bound ("03:00", "03:00:00,500") or a
// full date-time typed by the user into a value on a neutral day. The second
// result says whether a fractional second was given.
func parseClockPoint(s string) (time.Time, timePrecision, error) {
	s = strings.TrimSpace(s)
	if m := reClockPoint.FindStringSubmatch(s); m != nil {
		hour := atoi([]byte(m[1]))
		minute := atoi([]byte(m[2]))
		second := 0
		if m[3] != "" {
			second = atoi([]byte(m[3]))
		}
		if hour > 23 || minute > 59 || second > 59 {
			return time.Time{}, precSecond, fmt.Errorf("时间超出范围：%s", s)
		}
		ns := 0
		prec := precMinute
		if m[3] != "" {
			prec = precSecond
		}
		if m[4] != "" {
			ns = fractionNanos(m[4])
			prec = precNano
		}
		return time.Date(2000, 1, 1, hour, minute, second, ns, time.Local), prec, nil
	}
	// A full date-time is accepted too; only its clock part is used.
	t, prec, err := ParseClock(s)
	if err != nil {
		return time.Time{}, precSecond, fmt.Errorf("时间格式应为 HH:MM:SS（如 03:00:00，可带毫秒 ,500），或完整日期时间")
	}
	return time.Date(2000, 1, 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.Local), prec, nil
}

// parseClockRange validates the clock-only bounds used for time-only logs.
func parseClockRange(startText, endText string) (start, end time.Time, err error) {
	if strings.TrimSpace(startText) == "" {
		return start, end, fmt.Errorf("请填写开始时间（时:分:秒），例如 03:00:00")
	}
	if strings.TrimSpace(endText) == "" {
		return start, end, fmt.Errorf("请填写结束时间（时:分:秒），例如 04:00:00")
	}
	start, _, err = parseClockPoint(startText)
	if err != nil {
		return start, end, fmt.Errorf("开始时间不正确：%v", err)
	}
	end, prec, err := parseClockPoint(endText)
	if err != nil {
		return start, end, fmt.Errorf("结束时间不正确：%v", err)
	}
	switch prec {
	case precSecond:
		end = end.Add(time.Second - time.Nanosecond)
	case precMinute:
		end = end.Add(time.Minute - time.Nanosecond)
	}
	return start, end, nil
}

func newAppState() *appState {
	st := &appState{}
	dark := systemDarkTheme()
	st.appearance = kit.NewAppearance(dark, kit.Neutral)

	cfg, path, cfgErr := LoadConfig()
	if cfg.Dark != nil {
		st.appearance.Dark.Set(*cfg.Dark)
	}
	st.configPath = path
	st.defNotepadDir = EffectiveNotepadDir(cfg)
	st.notepadDir = ui.NewSignal(cfg.NotepadDir)
	st.editorMode = ui.NewSignal(EffectiveEditorMode(cfg))
	st.editorExe = ui.NewSignal(cfg.EditorExe)
	st.editorArgs = ui.NewSignal(cfg.EditorArgs)
	st.inPlace = ui.NewSignal(cfg.InPlace)
	st.deleteOriginal = ui.NewSignal(cfg.DeleteOriginal)
	st.openInNotepad = ui.NewSignal(cfg.OpenInNotepad)
	st.configNote = ui.NewSignal("")
	if cfgErr != nil {
		st.configNote.Set(cfgErr.Error())
	}

	st.logPath = ui.NewSignal(cfg.LastLog)
	st.startText = ui.NewSignal(cfg.LastStart)
	st.endText = ui.NewSignal(cfg.LastEnd)
	st.fileHint = ui.NewSignal("")
	st.formatChoice = ui.NewSignal("auto")
	if id := strings.TrimSpace(cfg.TimeFormat); id != "" && id != "auto" && findFormat(id) != nil {
		st.formatChoice.Set(id)
	}
	st.detectedInfo = ui.NewSignal("")
	st.timeOnly = ui.NewSignal(false)
	st.clockStart = ui.NewSignal("")
	st.clockEnd = ui.NewSignal("")
	// Clock bounds for time-only logs: reuse stored clock values, else derive
	// the clock part from last datetime range, else a sensible default.
	cs, ce := strings.TrimSpace(cfg.LastStartTime), strings.TrimSpace(cfg.LastEndTime)
	if cs == "" || ce == "" {
		if t, _, err := ParseClock(cfg.LastStart); err == nil {
			cs = t.Format("15:04:05")
		}
		if t, _, err := ParseClock(cfg.LastEnd); err == nil {
			ce = t.Format("15:04:05")
		}
	}
	if cs == "" {
		cs = "00:00:00"
	}
	if ce == "" {
		ce = "23:59:59"
	}
	st.clockStart.Set(cs)
	st.clockEnd.Set(ce)

	st.running = ui.NewSignal(false)
	st.dismissed = ui.NewSignal(false)
	st.progress = ui.NewSignal(0.0)
	st.stage = ui.NewSignal("")
	st.lastResult = ui.NewSignalFunc[*TrimResult](nil, func(a, b *TrimResult) bool { return a == b })
	st.failure = ui.NewSignal("")
	st.notice = ui.NewSignal("")
	st.badPath = ui.NewSignal(false)
	st.badStart = ui.NewSignal(false)
	st.badEnd = ui.NewSignal(false)
	st.scroll = ui.NewScrollState()
	st.confirm = ui.NewSignal(false)
	st.confirmTitle = ui.NewSignal("")
	st.confirmMessage = ui.NewSignal("")
	if p := cfg.LastLog; p != "" {
		st.fileHint.Set(fileInfoLine(p))
	}
	if st.formatChoice.Peek() != "auto" {
		if f := findFormat(st.formatChoice.Peek()); f != nil {
			st.timeOnly.Set(f.ID == "timeonly")
			st.detectedInfo.Set("当前使用指定格式：" + f.Name + "（" + f.Example + "）")
		}
	}
	return st
}

// systemDarkTheme reports whether the initial theme is dark. It is only safe
// to inspect ui.Current() inside a window; outside one (unit tests) we fall
// back to light, which the theme switch can change anyway.
func systemDarkTheme() (dark bool) {
	defer func() {
		if recover() != nil {
			dark = false
		}
	}()
	if th := ui.Untrack(ui.Current().Theme); th != nil {
		return th.Dark
	}
	return false
}

// fileInfoLine returns a short human description of a file or "" when missing.
func fileInfoLine(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return "这是一个文件夹，请选择具体的日志文件"
	}
	return fmt.Sprintf("%s  ·  修改时间 %s", humanBytes(info.Size()), info.ModTime().Format("2006-01-02 15:04:05"))
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(n)/float64(div), "KMGTP"[exp])
}

// persist saves configuration + last inputs; called from UI handlers (main thread).
func (st *appState) persist() {
	cfg := Config{
		NotepadDir:     strings.TrimSpace(st.notepadDir.Peek()),
		EditorMode:     EffectiveEditorMode(Config{EditorMode: st.editorMode.Peek()}),
		EditorExe:      strings.TrimSpace(st.editorExe.Peek()),
		EditorArgs:     strings.TrimSpace(st.editorArgs.Peek()),
		InPlace:        st.inPlace.Peek(),
		DeleteOriginal: st.deleteOriginal.Peek(),
		OpenInNotepad:  st.openInNotepad.Peek(),
		TimeFormat:     st.formatChoice.Peek(),
		LastLog:        strings.TrimSpace(st.logPath.Peek()),
		LastStart:      strings.TrimSpace(st.startText.Peek()),
		LastEnd:        strings.TrimSpace(st.endText.Peek()),
		LastStartTime:  strings.TrimSpace(st.clockStart.Peek()),
		LastEndTime:    strings.TrimSpace(st.clockEnd.Peek()),
	}
	dark := st.appearance.Dark.Peek()
	cfg.Dark = &dark
	if _, err := SaveConfig(cfg); err != nil {
		st.configNote.Set("配置保存失败：" + err.Error())
	}
}

// detectFileFormat samples a log file and reports which format was found.
func detectFileFormat(path string, ref time.Time) (*DetectResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return DetectLogFormat(f, ref)
}

// refreshDetection updates the "detected format" hint for the current path
// when the format choice is automatic. It never changes user inputs.
func (st *appState) refreshDetection() {
	if st.formatChoice.Peek() != "auto" {
		if f := findFormat(st.formatChoice.Peek()); f != nil {
			st.timeOnly.Set(f.ID == "timeonly")
			st.detectedInfo.Set("当前使用指定格式：" + f.Name + "（" + f.Example + "）")
		}
		return
	}
	path := strings.Trim(strings.TrimSpace(st.logPath.Peek()), `"`)
	if path == "" {
		st.detectedInfo.Set("")
		st.timeOnly.Set(false)
		return
	}
	if _, ok := resolveUserPath(path); !ok {
		st.detectedInfo.Set("")
		return
	}
	ref := time.Now()
	if s, _, err := ParseClock(st.startText.Peek()); err == nil {
		ref = s
	} else if s, _, err := parseClockPoint(st.clockStart.Peek()); err == nil {
		ref = s
	}
	det, err := detectFileFormat(path, ref)
	if err != nil {
		st.detectedInfo.Set("")
		return
	}
	if det.Format == nil {
		st.timeOnly.Set(false)
		st.detectedInfo.Set("未自动识别到时间戳，请确认日志格式，或在下方手动选择时间格式")
		return
	}
	st.timeOnly.Set(det.Format.ID == "timeonly")
	msg := fmt.Sprintf("已自动识别时间格式：%s（%s）", det.Format.Name, det.Format.Example)
	if det.Format.ID == "timeonly" {
		msg = "已识别为“仅时间、无日期”的日志，请填写开始与结束的时钟时间"
	}
	if det.Format.ID == "syslog" {
		msg += "；该格式不含年份，将按所选时间推算"
	}
	st.detectedInfo.Set(msg)
}

// editorArgsForOpen returns the current editor settings snapshot.
func (st *appState) editorArgsForOpen() (mode, notepadDir, exe, args string) {
	return st.editorMode.Peek(), st.notepadDir.Peek(), st.editorExe.Peek(), st.editorArgs.Peek()
}

// editorTargetHint describes the currently selected editor for inline hints.
func (st *appState) editorTargetHint() string {
	return "当前使用：" + EditorLabel(st.editorMode.Peek(), st.notepadDir.Peek(), st.editorExe.Peek()) + "。使用上面配置的编辑工具打开处理结果文件。"
}

// ---------------------------------------------------------------------------
// Actions
// ---------------------------------------------------------------------------

func (st *appState) pickLogFile() {
	c := ui.Current()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:       "选择要精简的日志文件",
			DefaultPath: st.logPath.Peek(),
			Filters: []mygo.FileFilter{
				{Name: "日志文件 (*.log, *.txt, *.out)", Extensions: []string{"log", "txt", "out", "log.1", "json", "jsonl"}},
				{Name: "所有文件", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		picked := paths[0]
		c.Post(func() {
			st.logPath.Set(picked)
			st.fileHint.Set(fileInfoLine(picked))
			st.badPath.Set(false)
			st.refreshDetection()
			st.persist()
		})
	}()
}

func (st *appState) pickNotepadDir() {
	c := ui.Current()
	go func() {
		start := st.notepadDir.Peek()
		if strings.TrimSpace(start) == "" {
			start = st.defNotepadDir
		}
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:       "选择 Notepad++ 所在文件夹（包含 notepad++.exe）",
			DefaultPath: start,
			Directory:   true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		picked := paths[0]
		c.Post(func() {
			if exe, ok := exeFromPath(picked); ok {
				st.notepadDir.Set(exe)
				st.notice.Set("")
				st.configNote.Set("")
			} else {
				st.notice.Set("所选文件夹中没有 notepad++.exe，请重新选择 Notepad++ 的安装目录。")
			}
			st.persist()
		})
	}()
}

// pickEditorExe lets the user choose any editor executable for the custom mode.
func (st *appState) pickEditorExe() {
	c := ui.Current()
	go func() {
		start := st.editorExe.Peek()
		if strings.TrimSpace(start) == "" || !pathExists(start) {
			start = ""
		}
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:       "选择用于打开精简日志的程序",
			DefaultPath: start,
			Filters: []mygo.FileFilter{
				{Name: "程序 (*.exe)", Extensions: []string{"exe"}},
				{Name: "所有文件", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		picked := paths[0]
		c.Post(func() {
			st.editorExe.Set(picked)
			st.badPath.Set(false)
			if _, err := ResolveCustomExe(picked); err == nil {
				st.notice.Set("")
				st.configNote.Set("")
			}
			st.persist()
		})
	}()
}

func (st *appState) resetNotepadDir() {
	st.notepadDir.Set("")
	st.configNote.Set("")
	st.notice.Set("")
	st.persist()
}

func (st *appState) onFormatChosen() {
	st.refreshDetection()
	st.persist()
}

// start validates the form and launches the worker. Runs on the main thread.
// When the chosen mode destroys data (rewriting the original or deleting it
// after trimming), the user is first asked for confirmation.
func (st *appState) start() {
	if st.running.Peek() || st.confirm.Peek() {
		return
	}
	plan, ok := st.validate()
	if !ok {
		return
	}
	if plan.inPlace {
		st.confirmTitle.Set("确认在原日志上直接精简？")
		st.confirmMessage.Set("程序会直接改写下面的原日志文件，只保留所选时间范围内的记录，范围外的日志将从原文件中永久移除，此操作不可撤销：\n" + plan.path +
			"\n\n如需保留原日志，请点击“取消”，然后关闭“在原日志文件上直接精简”开关（将改为生成新日志文件）。")
		st.confirm.Set(true)
		return
	}
	if plan.deleteOriginal {
		st.confirmTitle.Set("确认精简后删除原日志文件？")
		st.confirmMessage.Set("将先生成只含所选时间范围的新日志文件，写入成功后永久删除下面的原日志文件（不进入回收站），此操作不可撤销：\n" + plan.path +
			"\n\n如需保留原日志，请点击“取消”，然后关闭“精简完成后删除原日志文件”开关。")
		st.confirm.Set(true)
		return
	}
	st.launch(plan)
}

type runPlan struct {
	path           string
	opts           Options
	inPlace        bool
	deleteOriginal bool
	openInNotepad  bool
}

// validate checks the whole form and reports errors inline; it returns the
// resolved plan when the form is ready to run.
func (st *appState) validate() (runPlan, bool) {
	st.lastResult.Set(nil)
	st.failure.Set("")
	st.notice.Set("")
	st.configNote.Set("")
	st.badPath.Set(false)
	st.badStart.Set(false)
	st.badEnd.Set(false)

	fail := func(msg string, badPath, badStart, badEnd bool) {
		st.failure.Set(msg)
		st.badPath.Set(badPath)
		st.badStart.Set(badStart)
		st.badEnd.Set(badEnd)
	}

	path := strings.TrimSpace(st.logPath.Peek())
	if path == "" {
		fail("请先选择要精简的日志文件。", true, false, false)
		return runPlan{}, false
	}
	path = strings.Trim(path, `"`)
	if expanded, ok := resolveUserPath(path); ok {
		path = expanded
	} else {
		fail("找不到日志文件："+path, true, false, false)
		return runPlan{}, false
	}
	info, err := os.Stat(path)
	if err != nil {
		fail("无法访问日志文件："+err.Error(), true, false, false)
		return runPlan{}, false
	}
	if info.IsDir() {
		fail("所选路径是文件夹，请选择具体的日志文件。", true, false, false)
		return runPlan{}, false
	}

	// Resolve the timestamp format (auto-detect now so the decision is fresh).
	st.refreshDetection()
	formatSel := st.formatChoice.Peek()
	timeOnly := false
	if formatSel == "auto" {
		ref := time.Now()
		det, derr := detectFileFormat(path, ref)
		if derr != nil || det.Format == nil {
			fail("未在日志行首识别到受支持的时间戳。请在“日志时间格式”中选择与日志一致的格式，或确认日志文件是否正确。", true, false, false)
			return runPlan{}, false
		}
		timeOnly = det.Format.ID == "timeonly"
	} else {
		f := findFormat(formatSel)
		if f == nil {
			fail("所选日志时间格式无效，请重新选择。", false, false, false)
			return runPlan{}, false
		}
		timeOnly = f.ID == "timeonly"
	}
	if st.timeOnly.Peek() != timeOnly {
		st.timeOnly.Set(timeOnly)
	}

	var start, end, tstart, tend time.Time
	if timeOnly {
		cs, ce, cerr := parseClockRange(st.clockStart.Peek(), st.clockEnd.Peek())
		if cerr != nil {
			msg := cerr.Error()
			fail(msg, false, strings.Contains(msg, "开始时间"), strings.Contains(msg, "结束时间"))
			return runPlan{}, false
		}
		// Note: cs.After(ce) is allowed here and means the clock range crosses
		// midnight (e.g. 23:00:00 -> 01:00:00).
		tstart, tend = cs, ce
		// Dated equivalents (today) are only used for naming the output file.
		y, mo, d := time.Now().Date()
		start = time.Date(y, mo, d, cs.Hour(), cs.Minute(), cs.Second(), cs.Nanosecond(), time.Local)
		end = time.Date(y, mo, d, ce.Hour(), ce.Minute(), ce.Second(), ce.Nanosecond(), time.Local)
	} else {
		var perr error
		start, end, perr = ParseRange(st.startText.Peek(), st.endText.Peek())
		if perr != nil {
			msg := perr.Error()
			fail(msg, false, strings.Contains(msg, "开始时间"), strings.Contains(msg, "结束时间"))
			return runPlan{}, false
		}
	}

	inPlace := st.inPlace.Peek()
	deleteOriginal := st.deleteOriginal.Peek() && !inPlace
	openInNotepad := st.openInNotepad.Peek()
	mode, notepadDir, editorExe, _ := st.editorArgsForOpen()

	// Validate the editor location up-front when it will be needed.
	if openInNotepad {
		if _, err := ResolveEditor(mode, notepadDir, editorExe); err != nil {
			st.failure.Set(err.Error())
			return runPlan{}, false
		}
	}

	st.logPath.Set(path)
	st.persist()

	return runPlan{
		path: path,
		opts: Options{
			InputPath:      path,
			Start:          start,
			End:            end,
			InPlace:        inPlace,
			DeleteOriginal: deleteOriginal,
			TimeFormat:     formatSel,
			TimeStart:      tstart,
			TimeEnd:        tend,
		},
		inPlace:        inPlace,
		deleteOriginal: deleteOriginal,
		openInNotepad:  openInNotepad,
	}, true
}

// launch starts the background trimming goroutine for a validated plan.
func (st *appState) launch(plan runPlan) {
	opts := plan.opts
	wantOpen := plan.openInNotepad
	mode, notepadDir, editorExe, editorArgs := st.editorArgsForOpen()
	st.running.Set(true)
	st.dismissed.Set(false)
	st.progress.Set(0)
	st.stage.Set("正在扫描日志…")

	c := ui.Current()
	lastUI := time.Now()
	go func() {
		res, err := TrimLog(opts, func(done, total int64) {
			if total <= 0 {
				return
			}
			if time.Since(lastUI) < 80*time.Millisecond && done < total {
				return
			}
			frac := float64(done) / float64(total)
			c.Post(func() {
				st.progress.Set(frac)
				st.stage.Set(fmt.Sprintf("正在扫描日志… %s / %s", humanBytes(done), humanBytes(total)))
			})
			lastUI = time.Now()
		})
		if err != nil {
			msg := friendlyError(err, opts)
			c.Post(func() {
				st.running.Set(false)
				st.progress.Set(0)
				st.stage.Set("")
				st.failure.Set(msg)
				if strings.Contains(msg, "临时") || strings.Contains(msg, "占用") || strings.Contains(msg, "写入") || strings.Contains(msg, "替换") {
					st.badPath.Set(true)
				}
			})
			return
		}
		// Open with the configured editor (outside the UI thread; Start is quick).
		openErr := ""
		if wantOpen {
			c.Post(func() { st.stage.Set("正在用 " + EditorLabel(mode, notepadDir, editorExe) + " 打开结果文件…") })
			if err := OpenWithEditor(mode, notepadDir, editorExe, editorArgs, res.OutputPath); err != nil {
				openErr = err.Error()
			}
		}
		c.Post(func() {
			st.running.Set(false)
			st.progress.Set(1)
			st.stage.Set("")
			res.OpenErr = openErr
			st.lastResult.Set(res)
		})
	}()
}

func friendlyError(err error, opts Options) string {
	msg := err.Error()
	if opts.InPlace && (strings.Contains(msg, "Access is denied") || strings.Contains(msg, "being used by another process") || strings.Contains(msg, "拒绝访问") || strings.Contains(msg, "另一个程序正在使用")) {
		return "无法在原日志上直接精简：文件可能正被其他程序（如编辑器、采集进程）打开占用。请先关闭占用该文件的程序，或改用“生成新日志文件”模式（" + msg + "）"
	}
	return msg
}

func resolveUserPath(p string) (string, bool) {
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, strings.TrimLeft(p[1:], `\/`))
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if _, err := os.Stat(p); err == nil {
		return p, true
	}
	return p, false
}

// ---------------------------------------------------------------------------
// View
// ---------------------------------------------------------------------------

var (
	pageStyle = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0))
	mutedText = s.Of(s.FontSize(kit.TypeScale.SM))
)

// CurrentTokens returns the active theme tokens for the nearest KitProvider.
// Bindings may be flushed from unit tests outside any window context, so a
// missing window falls back to the default light palette instead of panicking.
func CurrentTokens() (t kit.Tokens) {
	defer func() {
		if recover() != nil {
			t = kit.Palette(false, kit.Neutral)
		}
	}()
	return kit.CurrentTokens()()
}

// liveTokensReader returns the reactive token reader of the nearest
// KitProvider and reports whether one exists. It never panics so bindings
// evaluated outside a window (unit tests flushing signals) degrade to static
// palette colors.
func liveTokensReader() (reader func() kit.Tokens, ok bool) {
	defer func() {
		if recover() != nil {
			reader, ok = nil, false
		}
	}()
	r := kit.CurrentTokens()
	return r, true
}

// formatOptions lists the choices for the format dropdown: auto plus formats.
func formatOptions() []string {
	out := []string{"auto"}
	for _, f := range logFormats {
		out = append(out, f.ID)
	}
	return out
}

func formatOptionName(id string) string {
	if id == "auto" {
		return "自动识别（推荐）"
	}
	if f := findFormat(id); f != nil {
		return f.Name
	}
	return id
}

// editorModeOptions lists the editor choices.
func editorModeOptions() []string {
	return []string{EditorNotepad, EditorSystem, EditorCustom}
}

func editorOptionName(mode string) string {
	switch mode {
	case EditorSystem:
		return "系统默认程序"
	case EditorCustom:
		return "自定义编辑工具…"
	default:
		return "Notepad++（默认）"
	}
}

func (st *appState) view() {
	kit.KitProvider(st.appearance, func() {
		st.titleBar()
		kit.ScrollArea(kit.ScrollAreaOptions{
			Label:     "日志精简工具",
			FadeEdges: true,
			FadeColor: s.Palette.Background,
			State:     st.scroll,
			Style:     []s.Attr{s.Grow(1), s.Width(s.Fill), s.MinWidth(0), s.MinHeight(0)},
		}, func() {
			ui.Column().BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Padding(24, 28, 36, 28)).Children(func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.MaxWidth(980), s.MinWidth(0), s.Gap(18)).Children(func() {
					st.headerBlock()
					st.resultBanner()
					st.inputCard()
					st.runButtonRow()
					st.configCard()
					st.resultCard()
					st.footerNote()
				})
			})
		})
		kit.ToastStack(kit.ToastOptions{})
		st.confirmDialog()
	})
}

// confirmDialog asks before a destructive run (rewriting or deleting the original).
func (st *appState) confirmDialog() {
	ui.AlertDialog(st.confirm, st.confirmTitle, st.confirmMessage,
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "确认执行", OnClick: func() {
			plan, ok := st.validate()
			if !ok {
				return
			}
			st.launch(plan)
		}},
	)
}

// appVersion is shown by --version and referenced in user-facing text.
const appVersion = "1.1.1"

// titleBar renders the integrated title bar with the app mark, name and the
// appearance switch. The minimize / maximize / close buttons are the native
// ones MyGo draws over the hidden title bar (the Windows 11 caption style),
// so this bar must not draw a second set: ShowWindowControls stays false and
// kit.TitleBar reserves the right-hand room from ui.Context.TitleBar().
func (st *appState) titleBar() {
	kit.TitleBar(kit.TitleBarOptions{
		Label:              "日志精简工具标题栏",
		MinHeight:          52,
		ShowWindowControls: false,
		Window:             mygo.CurrentWindow(),
		Leading: func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
				ui.Box().BaseStyle(s.Size(30), s.Radius(9), s.Align(s.Center), s.Justify(s.Center)).Style(s.Dynamic(func() s.Attr {
					t := CurrentTokens()
					return s.Of(s.Background(t.Foreground), s.TextColor(t.Background))
				})).Children(func() {
					ui.Icon(lucide.Scissors).BaseStyle(s.Size(16), s.NoShrink(true)).AccessHidden(true)
				})
				ui.Text("日志精简工具").BaseStyle(s.FontSize(14), s.FontWeight(s.Semibold), s.NoWrap(true))
				ui.Show(func() bool { return st.running.Get() }, func() {
					kit.BadgeWith("处理中", kit.BadgeOptions{Tone: kit.BadgeInfo, Size: kit.Small, Pill: true, Dot: true})
				})
			})
		},
		Trailing: func() {
			kit.ThemeSwitch(st.appearance, kit.Override{
				Style: []s.Attr{s.Size(34), s.MinHeight(34), s.Radius(10), s.AlignSelf(s.Center)},
			})
		},
	})
}

func (st *appState) headerBlock() {
	ui.Column().BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Padding(2, 2, 0, 2)).Children(func() {
		ui.Text("日志时间范围精简").BaseStyle(s.FontSize(28), s.FontWeight(s.Semibold), s.LetterSpacing(-0.4))
		ui.Text("从大日志中只保留你关心的那一段时间，生成一份干净的新日志并用你配置的编辑工具打开。自动识别常见日志时间格式，堆栈等多行日志随所属记录一起保留或删除。").Style(mutedText, s.TextColor(func() s.Color { return CurrentTokens().TextSecondary }))
	})
}

func (st *appState) resultBanner() {
	ui.Show(func() bool { s := st.failure.Get(); return s != "" }, func() {
		kit.Alert("无法完成精简", kit.NoticeOptions{Tone: kit.ErrorTone, Description: st.failure.Peek()})
	})
}

func (st *appState) inputCard() {
	kit.Card("选择日志与时间范围", kit.CardOptions{
		Heading: kit.Override{Leading: func() {
			ui.Icon(lucide.FileSearch).BaseStyle(s.Size(18), s.NoShrink(true)).Style(s.TextColor(func() s.Color { return CurrentTokens().Foreground }))
		}},
	}, func() {
		// Log file picker row
		kit.Field("日志文件", kit.FieldOptions{State: kit.NewField(st.logPath, func(v string) string {
			if st.badPath.Get() && strings.TrimSpace(v) == "" {
				return "请选择日志文件"
			}
			return ""
		}), Description: "支持 UTF-8、GBK/ANSI 等常见编码；日志行以时间戳开头，例如 2026-12-17 03:06:03,752 INFO class com.xxx."}, func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
				kit.TextInput(st.logPath, kit.InputOptions{Placeholder: `例如 D:\logs\server.log 或 \\服务器\共享\app.log`}).OnSubmit(func() {
					st.fileHint.Set(fileInfoLine(strings.TrimSpace(st.logPath.Peek())))
					st.refreshDetection()
				}).OnChange(func() {
					st.fileHint.Set(fileInfoLine(strings.TrimSpace(st.logPath.Peek())))
				}).Style(s.Grow(1), s.MinWidth(0))
				kit.Button("浏览…", kit.ButtonOptions{Variant: kit.Secondary}).OnClick(st.pickLogFile)
			})
			ui.Show(func() bool { return st.fileHint.Get() != "" }, func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Icon(lucide.Info).BaseStyle(s.Size(13), s.NoShrink(true)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
					ui.Text(st.fileHint.Get).BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
				})
			})
		})

		// Log timestamp format selector
		kit.Field("日志时间格式", kit.FieldOptions{Description: "默认自动识别；如果识别不准或日志时间写法特殊，可在此手动指定。"}, func() {
			kit.Select(st.formatChoice, formatOptions(), kit.SelectOptions{
				Label:       "日志时间格式",
				Placeholder: "自动识别（推荐）",
				Name:        formatOptionName,
				OnChange:    func(string) { st.onFormatChosen() },
				Trigger:     kit.Override{Style: []s.Attr{s.Width(s.Fill), s.MinWidth(0)}},
			})
			ui.Show(func() bool { return st.detectedInfo.Get() != "" }, func() {
				ui.Text(st.detectedInfo.Get).BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextSecondary }))
			})
		})

		// Time range: dated inputs, or clock-only inputs for time-only logs.
		ui.Show(func() bool { return !st.timeOnly.Get() }, func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(14), s.Width(s.Fill), s.MinWidth(0), s.Wrap(true)).Children(func() {
				ui.Column().BaseStyle(s.Grow(1), s.MinWidth(260), s.Gap(6)).Children(func() {
					kit.Field("开始时间（包含）", kit.FieldOptions{State: kit.NewField(st.startText, func(v string) string {
						if strings.TrimSpace(v) == "" {
							return ""
						}
						if _, _, err := ParseClock(v); err != nil {
							return "开始时间格式不正确"
						}
						return ""
					}), Description: "支持 2026-12-17 03:00:00、2026/12/17 03:00、2026-12-17T03:00:00,752；可带毫秒 ,000 或 .000；只写日期从当天 0 点开始"}, func() {
						kit.TextInput(st.startText, kit.InputOptions{Placeholder: "2026-12-17 03:00:00"}).OnSubmit(st.start)
					})
				})
				ui.Column().BaseStyle(s.Grow(1), s.MinWidth(260), s.Gap(6)).Children(func() {
					kit.Field("结束时间（包含）", kit.FieldOptions{State: kit.NewField(st.endText, func(v string) string {
						if strings.TrimSpace(v) == "" {
							return ""
						}
						if _, _, err := ParseClock(v); err != nil {
							return "结束时间格式不正确"
						}
						return ""
					}), Description: "只写到秒包含整秒；写到分钟或日期包含到该单位末尾；写了毫秒则精确到毫秒"}, func() {
						kit.TextInput(st.endText, kit.InputOptions{Placeholder: "2026-12-17 03:10:00"}).OnSubmit(st.start)
					})
				})
			})
		})
		ui.Show(func() bool { return st.timeOnly.Get() }, func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(14), s.Width(s.Fill), s.MinWidth(0), s.Wrap(true)).Children(func() {
				ui.Column().BaseStyle(s.Grow(1), s.MinWidth(260), s.Gap(6)).Children(func() {
					kit.Field("开始时间（时:分[:秒]，包含）", kit.FieldOptions{State: kit.NewField(st.clockStart, func(v string) string {
						if strings.TrimSpace(v) == "" {
							return ""
						}
						if _, _, err := parseClockPoint(v); err != nil {
							return "开始时间格式不正确"
						}
						return ""
					}), Description: "日志没有日期，只需填写时钟时间，如 03:00:00 或 03:00:00,500；跨零点的范围也可用（结束早于开始时按跨零点处理）"}, func() {
						kit.TextInput(st.clockStart, kit.InputOptions{Placeholder: "03:00:00"}).OnSubmit(st.start)
					})
				})
				ui.Column().BaseStyle(s.Grow(1), s.MinWidth(260), s.Gap(6)).Children(func() {
					kit.Field("结束时间（时:分[:秒]，包含）", kit.FieldOptions{State: kit.NewField(st.clockEnd, func(v string) string {
						if strings.TrimSpace(v) == "" {
							return ""
						}
						if _, _, err := parseClockPoint(v); err != nil {
							return "结束时间格式不正确"
						}
						return ""
					}), Description: "如 04:00:00；只写到秒包含整秒，写到分钟包含整分钟"}, func() {
						kit.TextInput(st.clockEnd, kit.InputOptions{Placeholder: "04:00:00"}).OnSubmit(st.start)
					})
				})
			})
		})

		// Presets
		ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Text("快捷填充：").BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
			type preset struct{ label, kind, startOff, endOff string }
			presets := []preset{
				{"填写示例", "date", "2026-12-17 03:00:00", "2026-12-17 03:10:00"},
				{"现在往前 10 分钟", "date", "now-10m", "now"},
				{"现在往前 1 小时", "date", "now-1h", "now"},
				{"今天 00:00 至今", "date", "today", "now"},
				{"昨天全天", "date", "yesterday", "yesterday-end"},
				{"今天全天", "date", "today", "today-end"},
				{"仅看某一秒", "date", "now", "now"},
			}
			if st.timeOnly.Get() {
				presets = []preset{
					{"填写示例", "clock", "03:00:00", "03:10:00"},
					{"最近 10 分钟", "clock", "now-10m", "now"},
					{"最近 1 小时", "clock", "now-1h", "now"},
					{"全天", "clock", "00:00:00", "23:59:59"},
					{"整点这一小时", "clock", "hour-start", "hour-end"},
					{"仅看某一秒", "clock", "now", "now"},
				}
			}
			for _, p := range presets {
				preset := p
				kit.Button(preset.label, kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).OnClick(func() {
					now := time.Now()
					from, to := presetRange(preset.startOff, preset.endOff, preset.kind, now)
					if preset.kind == "clock" {
						st.clockStart.Set(from)
						st.clockEnd.Set(to)
					} else {
						st.startText.Set(from)
						st.endText.Set(to)
					}
					st.badStart.Set(false)
					st.badEnd.Set(false)
				})
			}
		})

		// Parsed preview
		ui.Show(func() bool {
			if st.timeOnly.Get() {
				_, _, err := parseClockRange(st.clockStart.Get(), st.clockEnd.Get())
				return err == nil
			}
			_, _, err := ParseRange(st.startText.Get(), st.endText.Get())
			return err == nil
		}, func() {
			kit.SurfaceMuted(func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
					ui.Icon(lucide.Clock).BaseStyle(s.Size(15), s.NoShrink(true)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextSecondary }))
					ui.Text(func() string {
						if st.timeOnly.Get() {
							start, end, err := parseClockRange(st.clockStart.Get(), st.clockEnd.Get())
							if err != nil {
								return ""
							}
							sClock, eClock := clockNanos(start), clockNanos(end)
							if sClock <= eClock {
								return fmt.Sprintf("将保留时钟时间在 %s  至  %s （含两端）之间的日志", formatClockNS(sClock), formatClockNS(eClock))
							}
							return fmt.Sprintf("所选范围跨零点：保留 %s 之后或 %s 之前的日志（含两端）", formatClockNS(sClock), formatClockNS(eClock))
						}
						start, end, err := ParseRange(st.startText.Get(), st.endText.Get())
						if err != nil {
							return ""
						}
						return fmt.Sprintf("将保留时间在 %s  至  %s （含两端）之间的日志", formatForDisplay(start), formatForDisplay(end))
					}).BaseStyle(s.FontSize(kit.TypeScale.SM), s.FontWeight(kit.TypeScale.LabelWeight)).Style(s.TextColor(func() s.Color { return CurrentTokens().Foreground }))
				})
			}, s.Padding(10, 14), s.Radius(kit.Radii.Control))
		})
	})
}

func formatForDisplay(t time.Time) string {
	if t.Nanosecond()%int(time.Millisecond) == 0 {
		return t.Format("2006-01-02 15:04:05.000")
	}
	return t.Format("2006-01-02 15:04:05.000000000")
}

// presetRange converts a tiny preset expression into concrete wall-clock text.
// kind is "date" (returns "YYYY-MM-DD HH:MM:SS") or "clock" (returns "HH:MM:SS").
// Both bounds have second precision only: the range parser treats a start
// without fraction as .000 and an end without fraction as covering the whole
// second, so "now" .. "now" spans exactly the current second.
func presetRange(startExpr, endExpr, kind string, now time.Time) (string, string) {
	layout := userLayout
	if kind == "clock" {
		layout = "15:04:05"
	}
	dayStart := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()) }
	yesterday := now.AddDate(0, 0, -1)
	hourStart := now.Truncate(time.Hour)
	resolve := func(expr string) string {
		switch expr {
		case "now":
			return now.Format(layout)
		case "now-10m":
			return now.Add(-10 * time.Minute).Format(layout)
		case "now-1h":
			return now.Add(-time.Hour).Format(layout)
		case "today":
			return dayStart(now).Format(layout)
		case "today-end":
			return dayStart(now).Add(24*time.Hour - time.Second).Format(layout)
		case "yesterday":
			return dayStart(yesterday).Format(layout)
		case "yesterday-end":
			return dayStart(yesterday).Add(24*time.Hour - time.Second).Format(layout)
		case "hour-start":
			return hourStart.Format("15:04:05")
		case "hour-end":
			return hourStart.Add(time.Hour - time.Second).Format("15:04:05")
		default:
			return expr
		}
	}
	return resolve(startExpr), resolve(endExpr)
}

func (st *appState) runButtonRow() {
	tokens := CurrentTokens()
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(14), s.Width(s.Fill), s.Wrap(true)).Children(func() {
		kit.Button(func() string {
			if st.running.Get() {
				return "正在精简…"
			}
			return "执行精简"
		}, kit.ButtonOptions{Variant: kit.Primary, Size: kit.Large, Override: kit.Override{
			Leading: func() {
				ui.Icon(func() *ui.SVG {
					if st.running.Get() {
						return lucide.LoaderCircle()
					}
					return lucide.Play()
				}).BaseStyle(s.Size(17), s.NoShrink(true)).Style(s.TextColor(func() s.Color { return tokens.Background }))
			},
		}}).Disabled(func() bool { return st.running.Get() }).OnClick(st.start)

		ui.Column().BaseStyle(s.Grow(1), s.MinWidth(180), s.Gap(3)).Children(func() {
			ui.Show(func() bool { return st.running.Get() }, func() {
				ui.Text(st.stage.Get).BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return tokens.TextSecondary }))
				kit.Progress(func() float64 { return st.progress.Get() }, "精简进度", s.Width(s.Fill))
			}, func() {
				ui.Text(func() string {
					editorName := EditorLabel(st.editorMode.Get(), st.notepadDir.Get(), st.editorExe.Get())
					open := "并用" + editorName + "打开"
					if !st.openInNotepad.Get() {
						open = "（不自动打开）"
					}
					if st.inPlace.Get() {
						return "将在原日志文件上直接精简（原文件会被改写）" + open
					}
					if st.deleteOriginal.Get() {
						return "将生成新日志文件，" + open + "，并删除原日志"
					}
					return "将生成新日志文件" + open + "，原日志保持不变"
				}).BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return tokens.TextMuted }))
			})
		})
	})
}

func (st *appState) configCard() {
	kit.Card("设置", kit.CardOptions{
		Heading: kit.Override{Leading: func() {
			ui.Icon(lucide.Settings).BaseStyle(s.Size(18), s.NoShrink(true)).Style(s.TextColor(func() s.Color { return CurrentTokens().Foreground }))
		}},
		Description: "设置会自动保存到程序目录的 config.json，下次启动继续生效。",
	}, func() {
		// ----- Editor selection -----
		kit.Field("用哪个工具打开精简后的日志", kit.FieldOptions{Description: "可选择 Notepad++、系统默认关联程序，或任意自定义编辑工具。"}, func() {
			kit.Select(st.editorMode, editorModeOptions(), kit.SelectOptions{
				Label:       "编辑工具",
				Placeholder: "Notepad++（默认）",
				Name:        editorOptionName,
				OnChange: func(string) {
					st.notice.Set("")
					st.persist()
				},
				Trigger: kit.Override{Style: []s.Attr{s.Width(s.Fill), s.MinWidth(0)}},
			})
		})

		// Notepad++ location (only relevant for the notepad mode)
		ui.Show(func() bool { return st.editorMode.Get() == EditorNotepad }, func() {
			kit.Field("Notepad++ 所在位置", kit.FieldOptions{Description: "指向 notepad++.exe 或其所在文件夹；留空时启动程序会自动探测注册表中的安装位置。"}, func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
					kit.TextInput(st.notepadDir, kit.InputOptions{Placeholder: func() string {
						if st.defNotepadDir != "" {
							return "自动探测：" + st.defNotepadDir
						}
						return `例如 F:\Notepad++\notepad++.exe`
					}(), Style: []s.Attr{s.Grow(1), s.MinWidth(0)}}).OnChange(func() { st.persist() })
					kit.Button("浏览…", kit.ButtonOptions{Variant: kit.Secondary}).OnClick(st.pickNotepadDir)
					kit.Button("自动探测", kit.ButtonOptions{Variant: kit.Ghost}).OnClick(st.resetNotepadDir)
				})
				ui.Show(func() bool { return st.defNotepadDir != "" }, func() {
					ui.Text("当前将使用：" + st.defNotepadDir).BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
				})
			})
		})

		// System default program hint
		ui.Show(func() bool { return st.editorMode.Get() == EditorSystem }, func() {
			ui.Text("将使用 Windows 对结果文件（.log/.txt 等）的默认关联程序打开，例如系统自带的记事本或其他你关联过的编辑器。").BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
		})

		// Custom editor settings
		ui.Show(func() bool { return st.editorMode.Get() == EditorCustom }, func() {
			ui.Column().BaseStyle(s.Gap(12), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
				ui.Column().BaseStyle(s.Gap(6), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
					ui.Text("自定义编辑工具程序").BaseStyle(s.FontSize(kit.TypeScale.SM), s.FontWeight(kit.TypeScale.LabelWeight))
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
						kit.TextInput(st.editorExe, kit.InputOptions{Placeholder: `例如 C:\Program Files\Microsoft VS Code\Code.exe、sublime_text.exe 或 notepad.exe`}).OnChange(func() {
							st.persist()
						}).OnSubmit(func() { st.persist() }).Style(s.Grow(1), s.MinWidth(0))
						kit.Button("浏览…", kit.ButtonOptions{Variant: kit.Secondary}).OnClick(st.pickEditorExe)
					})
					ui.Text(func() string {
						raw := strings.TrimSpace(st.editorExe.Get())
						if raw == "" {
							return "填写程序路径（.exe），或已加入 PATH 的命令名。"
						}
						if exe, err := ResolveCustomExe(raw); err == nil {
							return "已找到程序：" + exe
						} else {
							return err.Error()
						}
					}).BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.Dynamic(func() s.Attr {
						var t kit.Tokens
						if r, ok := liveTokensReader(); ok {
							t = r()
						} else {
							t = kit.Palette(false, kit.Neutral)
						}
						if raw := strings.TrimSpace(st.editorExe.Get()); raw != "" {
							if _, err := ResolveCustomExe(raw); err != nil {
								return s.TextColor(t.Danger)
							}
						}
						return s.TextColor(t.TextMuted)
					}))
				})
				ui.Column().BaseStyle(s.Gap(6), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
					ui.Text("启动参数（可选）").BaseStyle(s.FontSize(kit.TypeScale.SM), s.FontWeight(kit.TypeScale.LabelWeight))
					kit.TextInput(st.editorArgs, kit.InputOptions{Placeholder: `留空即直接传入文件路径；可用 {file} 指定文件位置，例如: -n {file} 或 --line 10 {file}`}).OnChange(func() {
						st.persist()
					})
					ui.Text("留空时按“程序 + 精简后日志路径”启动；需要固定参数时用 {file} 代表日志路径。").BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
				})
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Text("快速填入：").BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
					for _, p := range []struct{ label, name string }{
						{"记事本", "notepad.exe"},
						{"VS Code", "code.cmd"},
						{"HBuilderX", "HBuilderX.exe"},
					} {
						preset := p
						kit.Button(preset.label, kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).OnClick(func() {
							if exe, err := exec.LookPath(preset.name); err == nil {
								st.editorExe.Set(exe)
								st.notice.Set("")
							} else {
								// Not on PATH: just fill the command name so the user can browse to the full path.
								st.editorExe.Set(preset.name)
							}
							st.persist()
						})
					}
				})
			})
		})

		kit.Separator()

		// Mode switches
		ui.Column().BaseStyle(s.Gap(12), s.Width(s.Fill)).Children(func() {
			kit.Switch(st.inPlace, "在原日志文件上直接精简", kit.CheckOptions{
				Description: "关闭（默认）：保留原日志，在同一目录生成带时间范围后缀的新日志文件。开启：不产生新文件，直接改写原日志；若所选范围内没有日志则中止，不会清空原文件。",
			}).OnChange(func() { st.persist() })

			ui.Show(func() bool { return !st.inPlace.Get() }, func() {
				kit.Switch(st.deleteOriginal, "精简完成后删除原日志文件", kit.CheckOptions{
					Description: "仅在新文件模式有效：新日志写入并校验成功后才会删除原日志；若所选范围内没有日志则跳过删除。删除不进回收站，请确认原日志已有备份或不再需要。",
				}).OnChange(func() { st.persist() })
			})

			ui.Show(func() bool { return st.inPlace.Get() }, func() {
				ui.Text("提示：直接改写原文件属于不可撤销操作；如果原日志正被编辑器或其他程序占用，Windows 可能拒绝替换，请先关闭该文件或改用新文件模式。").BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().Warning }))
			})

			kit.Switch(st.openInNotepad, "精简完成后自动用编辑工具打开", kit.CheckOptions{
				Description: st.editorTargetHint(),
			}).OnChange(func() { st.persist() })
		})

		ui.Show(func() bool { return st.notice.Get() != "" }, func() {
			kit.Alert("提示", kit.NoticeOptions{Tone: kit.WarningTone, Description: st.notice.Peek()})
		})
		ui.Show(func() bool { return st.configNote.Get() != "" }, func() {
			ui.Text(st.configNote.Get).BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().Warning }))
		})
	})
}

func (st *appState) resultCard() {
	ui.Show(func() bool { return st.lastResult.Get() != nil }, func() {
		res := st.lastResult.Get()
		if res == nil {
			return
		}
		var badgeLabel string
		badgeTone := kit.BadgeSuccess
		switch {
		case res.OpenErr != "":
			badgeTone, badgeLabel = kit.BadgeWarning, "已生成，但打开失败"
		case res.DeleteErr != "":
			badgeTone, badgeLabel = kit.BadgeWarning, "已生成，但原日志未删除"
		case res.OriginalDeleted:
			badgeLabel = "完成，原日志已删除"
		case res.InPlace:
			badgeLabel = "已在原文件上精简"
		default:
			badgeLabel = "精简完成"
		}
		if res.DeleteSkipped != "" {
			badgeTone = kit.BadgeWarning
		}
		kit.Card("处理结果", kit.CardOptions{
			Heading: kit.Override{
				Leading: func() {
					ui.Icon(lucide.FileCheck).BaseStyle(s.Size(18), s.NoShrink(true)).Style(s.TextColor(func() s.Color { return CurrentTokens().Foreground }))
				},
				Trailing: func() {
					kit.BadgeWith(badgeLabel, kit.BadgeOptions{Tone: badgeTone, Size: kit.Small, Pill: true, Dot: false})
				},
			},
		}, func() {
			// Stat row
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(12), s.Width(s.Fill), s.Wrap(true)).Children(func() {
				statTiles := []struct {
					title, value string
				}{
					{"保留日志行", fmt.Sprintf("%d", res.KeptLines)},
					{"删去日志行", fmt.Sprintf("%d", res.RemovedLines)},
					{"原文件大小", humanBytes(res.InputBytes)},
					{"新文件大小", humanBytes(res.OutputBytes)},
				}
				for _, tile := range statTiles {
					t := tile
					kit.Surface(func() {
						ui.Column().BaseStyle(s.Gap(4), s.MinWidth(0)).Children(func() {
							ui.Text(t.title).BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
							ui.Text(t.value).BaseStyle(s.FontSize(22), s.FontWeight(s.Semibold), s.FontFeatures("tnum"))
						})
					}, s.Grow(1), s.MinWidth(150), s.Padding(14, 16), s.Radius(14), s.Gap(0))
				}
			})

			// Output path
			kit.SurfaceMuted(func() {
				ui.Column().BaseStyle(s.Gap(4), s.MinWidth(0), s.Width(s.Fill)).Children(func() {
					ui.Text("输出文件").BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
					ui.Text(res.OutputPath).BaseStyle(s.FontSize(kit.TypeScale.SM), s.FontWeight(kit.TypeScale.LabelWeight)).Selectable()
				})
			}, s.Padding(12, 14), s.Radius(kit.Radii.Control), s.Width(s.Fill))

			// Details
			ui.Column().BaseStyle(s.Gap(6), s.Width(s.Fill)).Children(func() {
				if !res.FirstKept.IsZero() || res.FirstKeptText != "" {
					first, last := res.FirstKeptText, res.LastKeptText
					if first == "" {
						first = formatForDisplay(res.FirstKept)
					}
					if last == "" {
						last = formatForDisplay(res.LastKept)
					}
					kit.KeyValue("保留的首条日志时间", first, kit.Override{})
					kit.KeyValue("保留的末条日志时间", last, kit.Override{})
				}
				how := "自动识别"
				if !res.FormatDetected {
					how = "手动指定"
				}
				kit.KeyValue("识别的日志时间格式", res.FormatName+"（"+how+"）", kit.Override{})
				kit.KeyValue("处理模式", func() string {
					if res.InPlace {
						return "在原日志上直接精简"
					}
					return "生成新日志文件"
				}(), kit.Override{})
			})

			ui.Show(func() bool { return res.RangeNote != "" }, func() {
				kit.Alert("时间比较说明", kit.NoticeOptions{Tone: kit.InfoTone, Description: res.RangeNote})
			})
			ui.Show(func() bool { return res.OpenErr != "" }, func() {
				kit.Alert("编辑工具未能打开结果文件", kit.NoticeOptions{Tone: kit.WarningTone, Description: res.OpenErr + "。结果文件已正常生成，可手动打开。"})
			})
			ui.Show(func() bool { return res.DeleteSkipped != "" }, func() {
				kit.Alert("原日志未删除", kit.NoticeOptions{Tone: kit.WarningTone, Description: res.DeleteSkipped})
			})
			ui.Show(func() bool { return res.DeleteErr != "" }, func() {
				kit.Alert("删除原日志失败", kit.NoticeOptions{Tone: kit.WarningTone, Description: "新日志已生成，但原日志可能正被其他程序占用：" + res.DeleteErr})
			})
			ui.Show(func() bool { return res.CleanupWarn != "" }, func() {
				kit.Alert("临时备份未能清理", kit.NoticeOptions{Tone: kit.WarningTone, Description: res.CleanupWarn})
			})
			ui.Show(func() bool { return res.KeptLines == 0 }, func() {
				kit.Alert("指定时间范围内没有任何日志", kit.NoticeOptions{Tone: kit.WarningTone, Description: "生成的新文件为空。请检查时间范围或日志时间格式。"})
			})

			// Actions
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
				kit.Button(func() string { return "用 " + EditorLabel(st.editorMode.Get(), st.notepadDir.Get(), st.editorExe.Get()) + " 打开" }, kit.ButtonOptions{Variant: kit.Secondary}).OnClick(func() {
					mode, notepadDir, exe, args := st.editorArgsForOpen()
					outPath := res.OutputPath
					c := ui.Current()
					go func() {
						err := OpenWithEditor(mode, notepadDir, exe, args, outPath)
						c.Post(func() {
							if err != nil {
								c.Toast(err.Error())
							} else {
								c.Toast("已用 " + EditorLabel(mode, notepadDir, exe) + " 打开 " + filepath.Base(outPath))
							}
						})
					}()
				})
				kit.Button("打开所在文件夹", kit.ButtonOptions{Variant: kit.Ghost}).OnClick(func() {
					openInExplorer(filepath.Dir(res.OutputPath))
				})
			})
		})
	})
}

func (st *appState) footerNote() {
	ui.Text("说明：时间按日志里的字面时间比较，不做时区换算（带 +08:00 / Z 等时区信息的时间戳会按其时区换算后比较）；无法识别为时间的续行（如 Java 异常堆栈）归属于上一条带时间戳的日志。").BaseStyle(s.FontSize(kit.TypeScale.XS)).Style(s.TextColor(func() s.Color { return CurrentTokens().TextMuted }))
}

// openInExplorer reveals dir in the system file manager (best effort).
func openInExplorer(dir string) {
	go func() {
		_ = exec.Command("explorer", dir).Start()
	}()
}

// ---------------------------------------------------------------------------
// main
// ---------------------------------------------------------------------------

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v") {
		fmt.Println("日志精简工具 " + appVersion)
		return
	}
	mygo.App.SetName("日志精简工具")
	mygo.App.WhenReady(func() {
		state := newAppState()
		chrome := kit.WindowChrome{
			Title:          "日志精简工具",
			Width:          1060,
			Height:         900,
			MinWidth:       760,
			MinHeight:      600,
			TitleBarHeight: 52,
			StateKey:       "logtrim-main",
			Appearance:     state.appearance,
			Content:        ui.View(state.view),
		}
		if runtime.GOOS == "darwin" {
			chrome.TrafficLightPosition = &mygo.Point{X: 16, Y: 19}
		}
		opts := windowOptions(chrome)
		win := mygo.NewWindow(opts)
		kit.ApplyWindowTheme(win, state.appearance)
		ui.Watch(state.appearance.Dark.Get, func(dark, _ bool) {
			kit.ApplyWindowTheme(win, state.appearance)
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// windowOptions builds the final window options. kit.WindowOptions turns the
// chrome into a window with its title bar hidden behind our own bar while
// MyGo keeps drawing the native caption buttons (minimize, maximize/restore,
// close, with Windows 11 snap layouts) at the top right. The app bar does not
// draw any buttons itself, so there is exactly one set. Both fields are pinned
// here so a library default change cannot bring a duplicate set back.
func windowOptions(chrome kit.WindowChrome) mygo.WindowOptions {
	opts := kit.WindowOptions(chrome)
	opts.TitleBarStyle = mygo.TitleBarHiddenInset
	opts.HideWindowButtons = false
	return opts
}

// Build note: release binaries must be linked as GUI-subsystem executables,
// otherwise Windows opens a console window next to the app:
//
//	go build -trimpath -ldflags "-H=windowsgui -s -w -X github.com/egoist/mygo.production=1" -o logtrim.exe .
//
// scripts/build.ps1 wraps that command, checks the PE subsystem is GUI and
// packages the release. A GUI-subsystem exe still prints to an already open
// terminal (so `logtrim.exe --version` works from a shell), but when started
// from Explorer, a shortcut or the Start menu Windows creates no console
// window for it.
