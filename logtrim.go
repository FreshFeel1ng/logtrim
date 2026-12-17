// Package main: streaming log trimming core.
//
// A log is a sequence of records. A record starts at a line whose beginning is
// a timestamp (for example "2026-12-17 03:06:03,752 INFO class com.xxx.").
// Lines without a leading timestamp (stack traces, wrapped messages, ...)
// belong to the record above them and are kept or dropped together with it.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const outputStampLayout = "20060102-150405"

// Options controls one trim run.
type Options struct {
	InputPath      string
	Start          time.Time // inclusive
	End            time.Time // inclusive
	InPlace        bool      // rewrite the input file instead of creating a new one
	DeleteOriginal bool      // new-file mode only: remove the input after success

	// TimeFormat forces a layout from logFormats (see timefmt.go). Empty means
	// auto-detect from the file content.
	TimeFormat string
	// TimeStart / TimeEnd optionally override the clock-time bounds used for
	// logs that carry no date at all (time-only formats). Zero means "use the
	// clock portion of Start/End". Ignored for dated logs.
	TimeStart time.Time
	TimeEnd   time.Time
}

// ProgressFunc receives the number of input bytes consumed so far and the
// total input size. It is called from the worker goroutine.
type ProgressFunc func(done, total int64)

// TrimResult describes a successful run.
type TrimResult struct {
	InputPath       string
	OutputPath      string
	InPlace         bool
	TotalLines      int64
	KeptLines       int64
	RemovedLines    int64
	InputBytes      int64
	OutputBytes     int64
	FirstKept       time.Time // zero for time-only logs
	LastKept        time.Time // zero for time-only logs
	FirstKeptText   string    // as shown in the result card
	LastKeptText    string
	FormatID        string
	FormatName      string
	FormatExample   string
	FormatDetected  bool   // true: auto-detected; false: chosen by the user
	TimeOnly        bool   // log records carry only a clock time, no date
	YearInferred    bool   // format has no year; inferred from the range
	MatchesInSample int64  // records matching the format among the sampled lines
	RangeNote       string // human hint about how the comparison was done
	OriginalDeleted bool   // new-file mode: the source file was removed
	DeleteErr       string
	DeleteSkipped   string // why the requested deletion was skipped
	CleanupWarn     string // non-fatal cleanup problem (e.g. leftover backup)
	// OpenErr is filled by the UI layer when launching the editor failed after
	// the file was produced successfully.
	OpenErr string
}

const maxLeadingBytes = 8 << 20 // 8 MiB of preamble without any timestamp is not our log format

// inRange keeps the historical helper for dated values.
func inRange(ts, start, end time.Time) bool {
	return !ts.Before(start) && !ts.After(end)
}

// uniqueOutputPath picks "name_trimmed_<start>_to_<end>.ext" next to the input,
// appending a counter if that name is already taken. Existing files are never
// overwritten.
func uniqueOutputPath(inputPath string, start, end time.Time) string {
	dir := filepath.Dir(inputPath)
	name := filepath.Base(inputPath)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	stamp := start.Format(outputStampLayout) + "_to_" + end.Format(outputStampLayout)
	candidate := filepath.Join(dir, fmt.Sprintf("%s_trimmed_%s%s", base, stamp, ext))
	if !pathExists(candidate) {
		return candidate
	}
	for i := 2; ; i++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s_trimmed_%s_%d%s", base, stamp, i, ext))
		if !pathExists(candidate) {
			return candidate
		}
	}
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// timeOnlyBounds derives the clock-time bounds (nanoseconds since midnight)
// and an explanatory note for logs whose timestamps carry no date.
//
//	opts.TimeStart / TimeEnd (when set) are used as-is; otherwise the clock
//	portion of Start / End is used. A range spanning 24 hours or more keeps
//	every record. An end clock earlier than the start clock means the range
//	crosses midnight (e.g. 23:00 -> 01:00).
func timeOnlyBounds(opts Options) (startClock, endClock int64, note string) {
	wholeDay := false
	if !opts.TimeStart.IsZero() && !opts.TimeEnd.IsZero() {
		startClock, endClock = clockNanos(opts.TimeStart.In(time.Local)), clockNanos(opts.TimeEnd.In(time.Local))
		// A clock-only range equal to 00:00:00 .. 23:59:59.x (or wider than 24h) is a whole day.
		if opts.TimeEnd.Sub(opts.TimeStart) >= 24*time.Hour || (startClock == 0 && endClock >= int64(24*time.Hour)-1) {
			wholeDay = true
		}
	} else {
		startClock, endClock = clockNanos(opts.Start.In(time.Local)), clockNanos(opts.End.In(time.Local))
		if opts.End.Sub(opts.Start) >= 24*time.Hour {
			wholeDay = true
		}
	}
	if wholeDay {
		return 0, int64(24*time.Hour) - 1, "日志只有时间没有日期，所选范围覆盖全天，因此保留全部记录"
	}
	if startClock <= endClock {
		return startClock, endClock, fmt.Sprintf("日志只有时间没有日期，按时钟时间 %s 至 %s 比较（全天记录中只要时钟时间落在范围内就保留）", formatClockNS(startClock)[:8], formatClockNS(endClock)[:8])
	}
	return startClock, endClock, fmt.Sprintf("日志只有时间没有日期，所选范围跨零点：保留 %s 之后或 %s 之前的记录", formatClockNS(startClock)[:8], formatClockNS(endClock)[:8])
}

// formatChoicesText lists the supported layouts for error messages.
func formatChoicesText() string {
	var b strings.Builder
	for _, f := range logFormats {
		fmt.Fprintf(&b, "\n  · %s，例如 %s", f.Name, f.Example)
	}
	return b.String()
}

// TrimLog streams InputPath, writes the in-range records to a temporary file
// and only then publishes it (new file or atomic-ish in-place replacement).
// Memory use is bounded by the line length and a small preamble buffer.
func TrimLog(opts Options, progress ProgressFunc) (res *TrimResult, err error) {
	if progress == nil {
		progress = func(int64, int64) {}
	}
	inputPath, err := filepath.Abs(opts.InputPath)
	if err != nil {
		return nil, fmt.Errorf("无法解析日志文件路径：%v", err)
	}
	inFile, err := os.Open(inputPath)
	if err != nil {
		return nil, fmt.Errorf("无法打开日志文件：%v", err)
	}
	inputClosed := false
	defer func() {
		if !inputClosed {
			inFile.Close()
		}
	}()
	st, err := inFile.Stat()
	if err != nil {
		return nil, fmt.Errorf("无法读取日志文件信息：%v", err)
	}
	if st.IsDir() {
		return nil, errors.New("所选路径是文件夹，请选择具体的日志文件。")
	}
	totalBytes := st.Size()
	if totalBytes == 0 {
		return nil, errors.New("日志文件为空，没有可精简的内容。")
	}
	// UTF-16 / UTF-32 files are not ASCII-compatible; trimming by bytes would corrupt them.
	head := make([]byte, 4)
	hn, _ := inFile.ReadAt(head, 0)
	if hn >= 2 {
		le := head[0] == 0xFF && head[1] == 0xFE
		be := head[0] == 0xFE && head[1] == 0xFF
		utf32be := hn >= 4 && head[0] == 0x00 && head[1] == 0x00 && head[2] == 0xFE && head[3] == 0xFF
		if le || be || utf32be {
			return nil, errors.New("暂不支持 UTF-16 / UTF-32 编码的日志，请先转换为 UTF-8 或 ANSI/GBK 编码。")
		}
	}
	// UTF-16 without BOM (ASCII-heavy logs written as code units) shows up as NUL bytes.
	if hn >= 4 && ((head[0] != 0 && head[1] == 0 && head[2] != 0 && head[3] == 0) || (head[0] == 0 && head[1] != 0 && head[2] == 0 && head[3] != 0)) {
		return nil, errors.New("日志看起来是 UTF-16 编码（无 BOM），暂不支持，请先转换为 UTF-8 或 ANSI/GBK 编码。")
	}

	// Pick the timestamp layout: forced by the user or auto-detected.
	ref := opts.Start
	if ref.IsZero() {
		ref = time.Now()
	}
	var format *LogFormat
	detected := false
	matchesInSample := int64(0)
	forced := strings.TrimSpace(opts.TimeFormat)
	if forced == "auto" {
		forced = ""
	}
	if forced != "" {
		format = findFormat(forced)
		if format == nil {
			return nil, fmt.Errorf("不支持的日志时间格式：%s。支持的格式：%s", opts.TimeFormat, formatChoicesText())
		}
	} else {
		det, derr := DetectLogFormat(inFile, ref)
		if derr != nil {
			return nil, fmt.Errorf("检测日志时间格式失败：%v", derr)
		}
		if det.Format == nil {
			return nil, fmt.Errorf("未在日志行首识别到任何支持的时间戳。支持的格式：%s\n如果日志的时间确实在这些格式之中，可在界面上手动指定格式后重试。", formatChoicesText())
		}
		format = det.Format
		detected = true
		matchesInSample = int64(det.BestHits)
	}

	result := &TrimResult{InputPath: inputPath, InPlace: opts.InPlace, InputBytes: totalBytes,
		FormatID: format.ID, FormatName: format.Name, FormatExample: format.Example, FormatDetected: detected,
		MatchesInSample: matchesInSample, TimeOnly: format.ID == "timeonly", YearInferred: format.ID == "syslog"}
	finalPath := inputPath
	if !opts.InPlace {
		finalPath = uniqueOutputPath(inputPath, opts.Start, opts.End)
	}
	result.OutputPath = finalPath

	inDir := filepath.Dir(inputPath)
	tmpFile, err := os.CreateTemp(inDir, ".logtrim-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("无法在日志所在目录创建临时文件：%v", err)
	}
	tmpPath := tmpFile.Name()
	tmpClosed := false
	tmpPublished := false
	defer func() {
		if !tmpClosed {
			tmpFile.Close()
		}
		if !tmpPublished {
			os.Remove(tmpPath)
		}
	}()

	reader := bufio.NewReaderSize(inFile, 1<<20)
	writer := bufio.NewWriterSize(tmpFile, 1<<20)
	var bytesWritten int64
	writeLine := func(b []byte) error {
		n, werr := writer.Write(b)
		bytesWritten += int64(n)
		return werr
	}

	// Effective bounds for clock-only logs (derived once, used by include()).
	startClock, endClock, clockNote := timeOnlyBounds(opts)
	_ = startClock
	_ = endClock

	var (
		haveEntry  bool
		current    parsedStamp
		leading    [][]byte
		leadingLen int64
		parsed     int64
		kept       int64
		lines      int64
		bytesRead  int64
		firstKept  parsedStamp
		haveFirst  bool
		lastKept   parsedStamp
		yearAdd    int
		prevStamp  time.Time
	)
	lastReport := time.Now()

	include := func(ps parsedStamp) bool {
		if result.TimeOnly {
			if startClock == 0 && endClock == int64(24*time.Hour)-1 {
				return true // whole-day range
			}
			if startClock <= endClock {
				return ps.clockNS >= startClock && ps.clockNS <= endClock
			}
			return ps.clockNS >= startClock || ps.clockNS <= endClock
		}
		return !ps.t.Before(opts.Start) && !ps.t.After(opts.End)
	}

	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			bytesRead += int64(len(line))
			lines++
			ps, ok := parseLineWithFormat(format, line, ref)
			if ok {
				parsed++
				// Year-less formats (syslog): roll over to the next year when the
				// log continues past New Year instead of jumping back.
				if result.YearInferred {
					if !prevStamp.IsZero() && ps.t.Before(prevStamp.AddDate(0, 0, -180)) {
						yearAdd++
					}
					if yearAdd != 0 {
						ps.t = ps.t.AddDate(yearAdd, 0, 0)
					}
					prevStamp = ps.t
				}
				if !haveEntry {
					haveEntry = true
					includeFirst := include(ps)
					for _, l := range leading {
						if includeFirst {
							if werr := writeLine(l); werr != nil {
								return nil, fmt.Errorf("写入临时文件失败：%v", werr)
							}
							kept++
						}
					}
					leading = nil
				}
				current = ps
				if include(current) {
					if werr := writeLine(line); werr != nil {
						return nil, fmt.Errorf("写入临时文件失败：%v", werr)
					}
					kept++
					if !haveFirst {
						firstKept, haveFirst = ps, true
					}
					lastKept = ps
				}
			} else if !haveEntry {
				// Preamble before the first timestamped record (banner, encoding header, ...).
				leadingLen += int64(len(line))
				if leadingLen > maxLeadingBytes {
					return nil, fmt.Errorf("文件开头超过 %d MB 仍未发现符合“%s”的时间戳，无法识别该日志格式。请确认日志格式或手动选择其他格式。", maxLeadingBytes>>20, format.Name)
				}
				leading = append(leading, append([]byte(nil), line...))
			} else if include(current) {
				// Continuation line (stack trace, wrapped message, ...) follows its record.
				if werr := writeLine(line); werr != nil {
					return nil, fmt.Errorf("写入临时文件失败：%v", werr)
				}
				kept++
			}

			if lines%4096 == 0 && time.Since(lastReport) >= 120*time.Millisecond {
				progress(bytesRead, totalBytes)
				lastReport = time.Now()
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, fmt.Errorf("读取日志文件失败：%v", readErr)
		}
	}

	if lines == 0 {
		return nil, errors.New("日志文件为空，没有可精简的内容。")
	}
	if parsed == 0 {
		return nil, fmt.Errorf("未在日志行首识别到符合“%s”的时间戳（示例：%s）。\n支持的格式：%s\n请在界面上选择与实际日志一致的格式后重试。", format.Name, format.Example, formatChoicesText())
	}
	if opts.InPlace && kept == 0 {
		// Never wipe an original log just because the chosen range matched nothing.
		return nil, errors.New("指定时间范围内没有任何日志记录，为避免原日志被清空，本次未做任何修改。")
	}

	if err := writer.Flush(); err != nil {
		return nil, fmt.Errorf("写入临时文件失败：%v", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return nil, fmt.Errorf("刷新临时文件失败：%v", err)
	}
	if err := tmpFile.Close(); err != nil {
		tmpClosed = true
		return nil, fmt.Errorf("关闭临时文件失败：%v", err)
	}
	tmpClosed = true
	if err := inFile.Close(); err != nil {
		return nil, fmt.Errorf("关闭日志文件失败：%v", err)
	}
	inputClosed = true

	result.TotalLines = lines
	result.KeptLines = kept
	result.RemovedLines = lines - kept
	result.OutputBytes = bytesWritten
	if haveFirst {
		result.FirstKeptText = stampText(firstKept)
		result.LastKeptText = stampText(lastKept)
		if !result.TimeOnly {
			result.FirstKept = stampDisplayTime(firstKept, format)
			result.LastKept = stampDisplayTime(lastKept, format)
		}
	}
	if result.TimeOnly {
		result.RangeNote = clockNote
	} else if result.YearInferred {
		if haveFirst {
			result.RangeNote = fmt.Sprintf("该日志格式不含年份，已按所选时间范围推算年份（首条保留记录为 %d 年）", firstKept.t.Year())
		}
	}

	if opts.InPlace {
		backup := fmt.Sprintf("%s.logtrim-bak-%d", inputPath, os.Getpid())
		if pathExists(backup) {
			backup = fmt.Sprintf("%s.logtrim-bak-%d-%d", inputPath, os.Getpid(), time.Now().UnixNano())
		}
		if rerr := os.Rename(inputPath, backup); rerr != nil {
			return nil, fmt.Errorf("无法替换原日志文件（可能正被 Notepad++ 等程序占用）：%v", rerr)
		}
		if rerr := os.Rename(tmpPath, inputPath); rerr != nil {
			// Put the untouched original back.
			_ = os.Rename(backup, inputPath)
			return nil, fmt.Errorf("无法写入精简后的原日志文件：%v", rerr)
		}
		tmpPublished = true
		if werr := os.Remove(backup); werr != nil {
			result.CleanupWarn = fmt.Sprintf("原日志已被精简，但临时备份未能删除：%s（%v）", backup, werr)
		}
	} else {
		if rerr := os.Rename(tmpPath, finalPath); rerr != nil {
			return nil, fmt.Errorf("无法生成新日志文件：%v", rerr)
		}
		tmpPublished = true
		outInfo, serr := os.Stat(finalPath)
		if serr != nil || outInfo.Size() != bytesWritten {
			_ = os.Remove(finalPath)
			return nil, errors.New("新日志文件写入后校验失败，已放弃本次结果，原文件未改动。")
		}
		if opts.DeleteOriginal {
			if kept == 0 {
				result.DeleteSkipped = "指定范围内没有任何日志，为安全起见没有删除原日志文件。"
			} else if derr := os.Remove(inputPath); derr != nil {
				result.DeleteErr = derr.Error()
			} else {
				result.OriginalDeleted = true
			}
		}
	}
	progress(totalBytes, totalBytes)
	return result, nil
}
