package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustRange(t *testing.T, from, to string) (time.Time, time.Time) {
	t.Helper()
	s, e, err := ParseRange(from, to)
	if err != nil {
		t.Fatalf("ParseRange(%q,%q): %v", from, to, err)
	}
	return s, e
}

func TestParseLogTimestamp(t *testing.T) {
	good := []struct {
		line string
		want string // formatted shownLayout
	}{
		{"2026-12-17 03:06:03,752 INFO class com.xxx.", "2026-12-17 03:06:03,752"},
		{"2026-12-17 03:06:03.7 WARN x", "2026-12-17 03:06:03,700"},
		{"2026-12-17 03:06:03 ERROR no millis", "2026-12-17 03:06:03,000"},
		{"\xEF\xBB\xBF2026-12-17 03:06:03,752 bom", "2026-12-17 03:06:03,752"},
		{"2026-12-17T03:06:03,752 iso-ish", "2026-12-17 03:06:03,752"},
		{"2026-12-17 23:59:59,9999999 extra", "2026-12-17 23:59:59,999"},
	}
	for _, c := range good {
		ts, ok := ParseLogTimestamp([]byte(c.line))
		if !ok {
			t.Errorf("expected timestamp in %q", c.line)
			continue
		}
		if got := ts.Format(shownLayout); got != c.want {
			t.Errorf("ParseLogTimestamp(%q) = %s, want %s", c.line, got, c.want)
		}
	}
	bad := []string{
		"",
		"    at com.xxx.Foo(Foo.java:10)",
		"INFO 2026-12-17 03:06:03,752 timestamp not at line start",
		"2026-13-17 03:06:03,752 bad month",
		"2026-02-30 03:06:03,752 bad day",
		"2026-12-17 24:00:00,000 bad hour",
		"2026-12-17 03:06:3 rest",
		"2026-12-17 03:06:03.123abc glued",
	}
	for _, l := range bad {
		if _, ok := ParseLogTimestamp([]byte(l)); ok {
			t.Errorf("unexpected timestamp parsed from %q", l)
		}
	}
	// Slash-separated dates are a supported variant now.
	if ts, ok := ParseLogTimestamp([]byte("2026/12/17 03:06:03,752 slash date")); !ok || ts.Format(shownLayout) != "2026-12-17 03:06:03,752" {
		t.Errorf("slash date not parsed: %v %v", ts, ok)
	}
}

func TestParseRange(t *testing.T) {
	s, e := mustRange(t, "2026-12-17 03:00:00", "2026-12-17 03:10:00")
	if s.Format(shownLayout) != "2026-12-17 03:00:00,000" || e.Format(shownLayout) != "2026-12-17 03:10:00,999" {
		t.Fatalf("whole-second end should be inclusive to .999: %s .. %s", s.Format(shownLayout), e.Format(shownLayout))
	}
	s, e = mustRange(t, "2026-12-17 03:00:00,500", "2026-12-17 03:00:02,250")
	if s.Format(shownLayout) != "2026-12-17 03:00:00,500" || e.Format(shownLayout) != "2026-12-17 03:00:02,250" {
		t.Fatalf("explicit fractions must be exact: %s .. %s", s.Format(shownLayout), e.Format(shownLayout))
	}
	s, e = mustRange(t, "2026-12-17 03:00:00.5", "2026-12-17 03:00:00.500")
	if s.Format(shownLayout) != "2026-12-17 03:00:00,500" || e.Format(shownLayout) != "2026-12-17 03:00:00,500" {
		t.Fatalf("dot fraction must equal comma fraction: %s .. %s", s.Format(shownLayout), e.Format(shownLayout))
	}
	for _, c := range [][2]string{
		{"", "2026-12-17 03:00:00"},
		{"2026-12-17 03:00:00", ""},
		{"不是时间", "2026-12-17 03:00:00"},
		{"2026-12-17 03:00:61", "2026-12-17 03:01:00"},
		{"2026-12-17 03:00:00,12x", "2026-12-17 04:00:00"},
		{"2026-12-17 04:00:00", "2026-12-17 03:00:00"},
	} {
		if _, _, err := ParseRange(c[0], c[1]); err == nil {
			t.Errorf("ParseRange(%q,%q) should fail", c[0], c[1])
		}
	}
}

const sampleLog = "2026-12-17 03:05:59,999 INFO startup banner\n" +
	"2026-12-17 03:06:00,000 INFO first in range\n" +
	"  at com.example.Before(Before.java:1)\n" +
	"2026-12-17 03:06:03,752 INFO class com.xxx.\n" +
	"java.lang.IllegalStateException: boom\n" +
	"\tat com.xxx.Foo.bar(Foo.java:10)\n" +
	"\tat com.xxx.Foo.main(Foo.java:20)\n" +
	"2026-12-17 03:06:03,753 WARN same ms +1 after keep\n" +
	"2026-12-17 03:10:00,500 INFO right in the middle\n" +
	"2026-12-17 03:10:01,000 ERROR trace follows\n" +
	"Caused by: java.lang.NullPointerException\n" +
	"2026-12-17 03:10:01,001 INFO outside end\n" +
	"2026-12-17 03:10:02,000 INFO later\n"

func writeTempLog(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTrimNewFileKeepsRecordsAndContinuations(t *testing.T) {
	in := writeTempLog(t, sampleLog)
	start, end := mustRange(t, "2026-12-17 03:06:00", "2026-12-17 03:10:01")
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.InPlace {
		t.Fatal("expected new-file mode")
	}
	if filepath.Dir(res.OutputPath) != filepath.Dir(in) {
		t.Errorf("output should be next to input: %s", res.OutputPath)
	}
	if !strings.Contains(filepath.Base(res.OutputPath), "_trimmed_20261217-030600_to_20261217-031001") {
		t.Errorf("unexpected output name %s", res.OutputPath)
	}
	got, err := os.ReadFile(res.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	wantLines := strings.Split(sampleLog, "\n")
	// Range 03:06:00 .. 03:10:01 (end without fraction means the whole second).
	// Kept: lines 1..11, i.e. from "03:06:00,000 first in range" through
	// "03:10:01,001 outside end". The 03:10:01,001 record is displayed as
	// "outside end" only because the sample was written with a second-based
	// boundary in mind; it is inside 03:10:01.xxx. Dropped: the leading
	// 03:05:59,999 record and the trailing 03:10:02,000 record.
	var want []string
	want = append(want, wantLines[1:12]...)
	if string(got) != strings.Join(want, "\n")+"\n" {
		t.Errorf("output mismatch.\n--- got ---\n%s\n--- want ---\n%s", got, strings.Join(want, "\n")+"\n")
	}
	// Original untouched
	orig, _ := os.ReadFile(in)
	if string(orig) != sampleLog {
		t.Error("original log was modified in new-file mode")
	}
	if res.OriginalDeleted {
		t.Error("original should not be deleted by default")
	}
	if res.TotalLines != 13 || res.KeptLines != 11 || res.RemovedLines != 2 {
		t.Errorf("stats wrong: total=%d kept=%d removed=%d", res.TotalLines, res.KeptLines, res.RemovedLines)
	}
	if res.FirstKept.Format(shownLayout) != "2026-12-17 03:06:00,000" || res.LastKept.Format(shownLayout) != "2026-12-17 03:10:01,001" {
		t.Errorf("first/last kept wrong: %s / %s", res.FirstKept.Format(shownLayout), res.LastKept.Format(shownLayout))
	}
	// No temp files left behind
	entries, _ := os.ReadDir(filepath.Dir(in))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".logtrim-") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

func TestTrimSecondRunDoesNotOverwrite(t *testing.T) {
	in := writeTempLog(t, sampleLog)
	start, end := mustRange(t, "2026-12-17 03:06:00", "2026-12-17 03:10:01")
	r1, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r1.OutputPath == r2.OutputPath {
		t.Errorf("second run overwrote first output: %s", r1.OutputPath)
	}
	if !strings.HasSuffix(r2.OutputPath, "_2.log") {
		t.Errorf("expected _2 suffix, got %s", r2.OutputPath)
	}
}

func TestTrimDeleteOriginalAfterSuccess(t *testing.T) {
	in := writeTempLog(t, sampleLog)
	start, end := mustRange(t, "2026-12-17 03:06:00", "2026-12-17 03:10:01")
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end, DeleteOriginal: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.OriginalDeleted {
		t.Fatalf("original should be deleted, err=%q skipped=%q", res.DeleteErr, res.DeleteSkipped)
	}
	if pathExists(in) {
		t.Error("original still exists")
	}
	if _, err := os.Stat(res.OutputPath); err != nil {
		t.Errorf("output missing: %v", err)
	}
}

func TestTrimNoMatchStillWritesEmptyAndSkipsDelete(t *testing.T) {
	in := writeTempLog(t, sampleLog)
	start, end := mustRange(t, "2027-01-01 00:00:00", "2027-01-01 01:00:00")
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end, DeleteOriginal: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.KeptLines != 0 || res.OutputBytes != 0 {
		t.Errorf("expected empty output, got kept=%d bytes=%d", res.KeptLines, res.OutputBytes)
	}
	if !pathExists(res.OutputPath) {
		t.Error("empty trimmed file should still be created in new-file mode")
	}
	if res.OriginalDeleted || res.DeleteSkipped == "" {
		t.Errorf("original must not be deleted when nothing matched: %+v", res)
	}
	if !pathExists(in) {
		t.Error("original was deleted despite empty range")
	}
}

func TestTrimInPlace(t *testing.T) {
	in := writeTempLog(t, sampleLog)
	if err := os.WriteFile(in, []byte("2026-12-17 03:05:59,999 INFO only early\n"+sampleLog), 0o644); err != nil {
		t.Fatal(err)
	}
	start, end := mustRange(t, "2026-12-17 03:06:03,752", "2026-12-17 03:06:03,753")
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end, InPlace: true, DeleteOriginal: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.InPlace || res.OutputPath != in {
		t.Errorf("in-place result paths wrong: %+v", res)
	}
	got, _ := os.ReadFile(in)
	want := "2026-12-17 03:06:03,752 INFO class com.xxx.\n" +
		"java.lang.IllegalStateException: boom\n" +
		"\tat com.xxx.Foo.bar(Foo.java:10)\n" +
		"\tat com.xxx.Foo.main(Foo.java:20)\n" +
		"2026-12-17 03:06:03,753 WARN same ms +1 after keep\n"
	if string(got) != want {
		t.Errorf("in-place content mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if res.OriginalDeleted {
		t.Error("in-place mode must not report original deleted")
	}
	entries, _ := os.ReadDir(filepath.Dir(in))
	for _, e := range entries {
		if e.Name() != "app.log" {
			t.Errorf("unexpected leftover file: %s", e.Name())
		}
	}
}

func TestTrimInPlaceRefusesEmptyResult(t *testing.T) {
	in := writeTempLog(t, sampleLog)
	start, end := mustRange(t, "2030-01-01 00:00:00", "2030-01-01 00:00:01")
	if _, err := TrimLog(Options{InputPath: in, Start: start, End: end, InPlace: true}, nil); err == nil {
		t.Fatal("expected error when in-place result would be empty")
	}
	got, _ := os.ReadFile(in)
	if string(got) != sampleLog {
		t.Error("original must stay intact when in-place is refused")
	}
}

func TestTrimUnknownFormat(t *testing.T) {
	in := writeTempLog(t, "plain text line\nanother line\n")
	start, end := mustRange(t, "2026-12-17 03:00:00", "2026-12-17 04:00:00")
	if _, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil); err == nil {
		t.Fatal("expected error for log without timestamps")
	}
	entries, _ := os.ReadDir(filepath.Dir(in))
	if len(entries) != 1 || entries[0].Name() != "app.log" {
		t.Errorf("no output or temp files should remain, got %v", entries)
	}
}

func TestTrimPreambleAndNoTrailingNewline(t *testing.T) {
	content := "\xEF\xBB\xBF==== exporter start ====\n" +
		"2026-12-17 03:00:00,000 keep me\n" +
		"2026-12-17 03:00:01,000 drop me\n" +
		"2026-12-17 03:00:02,000 keep tail without newline"
	in := writeTempLog(t, content)
	start, end := mustRange(t, "2026-12-17 03:00:00,000", "2026-12-17 03:00:00,500")
	// Add the tail record explicitly within range to test no-trailing-newline handling.
	if err := os.WriteFile(in, []byte("\xEF\xBB\xBF==== exporter start ====\n"+
		"2026-12-17 03:00:00,000 keep head\n"+
		"2026-12-17 03:00:00,100 keep tail without newline"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(res.OutputPath)
	want := "\xEF\xBB\xBF==== exporter start ====\n2026-12-17 03:00:00,000 keep head\n2026-12-17 03:00:00,100 keep tail without newline"
	if string(got) != want {
		t.Errorf("preamble/tail mismatch:\n%q\nwant\n%q", got, want)
	}
}

func TestTrimCRLFAndGBKBytesPreserved(t *testing.T) {
	// "中文" in GBK is D6 D0 CE C4; must pass through untouched as raw bytes.
	gbk := "\xD6\xD0\xCE\xC4"
	content := "2026-12-17 03:00:00,000 INFO " + gbk + "\r\n" +
		"2026-12-17 03:00:01,000 INFO drop\r\n"
	in := writeTempLog(t, content)
	start, end := mustRange(t, "2026-12-17 03:00:00,000", "2026-12-17 03:00:00,999")
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(res.OutputPath)
	want := "2026-12-17 03:00:00,000 INFO " + gbk + "\r\n"
	if string(got) != want {
		t.Errorf("GBK/CRLF bytes not preserved: % x", got)
	}
}

func TestTrimLargeManyRecords(t *testing.T) {
	var b strings.Builder
	base := time.Date(2026, 12, 17, 3, 0, 0, 0, time.Local)
	for i := 0; i < 120000; i++ {
		ts := base.Add(time.Duration(i) * time.Millisecond)
		b.WriteString(ts.Format("2006-01-02 15:04:05,000"))
		if i%3 == 0 {
			b.WriteString(" INFO class com.xxx. record\n\tat stack.frame(line)\n")
		} else {
			b.WriteString(" INFO class com.xxx. record\n")
		}
	}
	in := writeTempLog(t, b.String())
	start := base.Add(20000 * time.Millisecond)
	end := base.Add(29999 * time.Millisecond)
	var lastProgress int64
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end}, func(done, total int64) {
		if done < lastProgress {
			t.Errorf("progress went backwards: %d < %d", done, lastProgress)
		}
		lastProgress = done
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.KeptLines == 0 || res.RemovedLines == 0 {
		t.Fatalf("unexpected stats %+v", res)
	}
	if res.FirstKept != start || res.LastKept != end {
		t.Errorf("boundaries wrong: %s .. %s", res.FirstKept, res.LastKept)
	}
	got, _ := os.ReadFile(res.OutputPath)
	if !strings.HasPrefix(string(got), "2026-12-17 03:00:20,000 INFO") || !strings.Contains(string(got), "2026-12-17 03:00:29,999 INFO") {
		t.Errorf("output boundaries wrong")
	}
	if strings.Contains(string(got), "03:00:19,999") || strings.Contains(string(got), "03:00:30,000") {
		t.Errorf("out-of-range records leaked into output")
	}
	if lastProgress == 0 {
		t.Error("progress callback was never invoked")
	}
}
