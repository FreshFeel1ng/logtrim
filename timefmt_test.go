package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- flexible user input ------------------------------------------------

func TestParseClockFlexible(t *testing.T) {
	good := []struct {
		in   string
		want string
		prec timePrecision
	}{
		{"2026-12-17 03:00:00", "2026-12-17 03:00:00,000", precSecond},
		{"2026-12-17  3:05:09", "2026-12-17 03:05:09,000", precSecond},
		{"2026/12/17 03:00:00", "2026-12-17 03:00:00,000", precSecond},
		{"2026/1/7 3:00:00", "2026-01-07 03:00:00,000", precSecond},
		{"2026-12-17T03:00:00,752", "2026-12-17 03:00:00,752", precNano},
		{"2026-12-17T03:00:00.752", "2026-12-17 03:00:00,752", precNano},
		{"2026-12-17 03:00:00,7", "2026-12-17 03:00:00,700", precNano},
		{"2026-12-17 03:00", "2026-12-17 03:00:00,000", precMinute},
		{"2026-12-17", "2026-12-17 00:00:00,000", precDay},
		{"2026年12月17日 03:00:00", "2026-12-17 03:00:00,000", precSecond},
		{"2026年12月17日", "2026-12-17 00:00:00,000", precDay},
	}
	for _, c := range good {
		got, prec, err := ParseClock(c.in)
		if err != nil {
			t.Errorf("ParseClock(%q) error: %v", c.in, err)
			continue
		}
		if got.Format(shownLayout) != c.want || prec != c.prec {
			t.Errorf("ParseClock(%q) = %s prec %d, want %s prec %d", c.in, got.Format(shownLayout), prec, c.want, c.prec)
		}
	}
	for _, bad := range []string{"", "2026-13-01 00:00:00", "2026-02-30 00:00:00", "2026-12-17 24:00:00", "2026-12-17 03:61", "明天", "2026-12-17 03:00:00,abc", "2026-12"} {
		if _, _, err := ParseClock(bad); err == nil {
			t.Errorf("ParseClock(%q) should fail", bad)
		}
	}
}

func TestParseRangeEndCoverage(t *testing.T) {
	cases := []struct{ from, to, wantStart, wantEnd string }{
		{"2026-12-17", "2026-12-17", "2026-12-17 00:00:00,000", "2026-12-17 23:59:59,999999999"},
		{"2026-12-17", "2026-12-18", "2026-12-17 00:00:00,000", "2026-12-18 23:59:59,999999999"},
		{"2026-12-17 03:00", "2026-12-17 03:10", "2026-12-17 03:00:00,000", "2026-12-17 03:10:59,999999999"},
		{"2026-12-17 03:00:00", "2026-12-17 03:00:05", "2026-12-17 03:00:00,000", "2026-12-17 03:00:05,999999999"},
		{"2026-12-17 03:00:00,250", "2026-12-17 03:00:05,250", "2026-12-17 03:00:00,250", "2026-12-17 03:00:05,250"},
		{"2026/12/17 3:00", "2026/12/17T03:10:00.5", "2026-12-17 03:00:00,000", "2026-12-17 03:10:00,500"},
		{"2026-12-17 03:00:00", "2026-12-17 03:00:00", "2026-12-17 03:00:00,000", "2026-12-17 03:00:00,999999999"},
	}
	for _, c := range cases {
		s, e, err := ParseRange(c.from, c.to)
		if err != nil {
			t.Errorf("ParseRange(%q,%q): %v", c.from, c.to, err)
			continue
		}
		gs := s.Format("2006-01-02 15:04:05.000")
		ge := e.Format("2006-01-02 15:04:05.000")
		// Compare at millisecond display precision: the end bound covering a
		// whole second/day shows as ,999 here (truly it is .999999999).
		ws := strings.ReplaceAll(strings.ReplaceAll(c.wantStart, ",", "."), "999999999", "999")
		we := strings.ReplaceAll(strings.ReplaceAll(c.wantEnd, ",", "."), "999999999", "999")
		if gs != ws || ge != we {
			t.Errorf("ParseRange(%q,%q) = %s .. %s, want %s .. %s", c.from, c.to, gs, ge, ws, we)
		}
		// Verify the end really extends to the last nanosecond of the unit.
		if strings.HasSuffix(c.wantEnd, "999999999") && e.Nanosecond() != 999999999 {
			t.Errorf("ParseRange(%q,%q) end should be .999999999, got ns=%d", c.from, c.to, e.Nanosecond())
		}
	}
	if _, _, err := ParseRange("2026-12-17 03:00:00,500", "2026-12-17 03:00:00,499"); err == nil {
		t.Error("exact fractional start after end must fail")
	}
}

// ---- many log timestamp layouts -----------------------------------------

func TestSupportedLogFormats(t *testing.T) {
	ref := time.Date(2026, 12, 17, 4, 0, 0, 0, time.Local)
	cases := []struct {
		line string
		id   string
		want string // displayed in local time as 2006-01-02 15:04:05.000
	}{
		{"2026-12-17 03:06:03,752 INFO class com.xxx.", "iso", "2026-12-17 03:06:03.752"},
		{"2026-12-17 03:06:03.7 WARN dot millis", "iso", "2026-12-17 03:06:03.700"},
		{"2026-12-17 03:06:03 ERROR no millis", "iso", "2026-12-17 03:06:03.000"},
		{"2026-12-17T03:06:03+08:00 INFO offset", "iso", ""},
		{"2026-12-17 03:06:03,123456789 INFO nanos", "iso", "2026-12-17 03:06:03.123"},
		{"[2026-12-17 03:06:03,752] bracketed", "iso", "2026-12-17 03:06:03.752"},
		{"2026/12/17 03:06:03 INFO slash", "iso", "2026-12-17 03:06:03.000"},
		{"2026-12-17 3:06:03 single-digit hour", "iso", "2026-12-17 03:06:03.000"},
		{"[17/Dec/2026:03:06:03 +0800] GET / HTTP/1.1", "clf", ""},
		{"127.0.0.1 - - [17/Dec/2026:03:06:03 +0800] \"GET / HTTP/1.1\" 200", "clf", ""},
		{"[Thu Dec 17 03:06:03.752000 2026] [core:error] file not found", "ctime", "2026-12-17 03:06:03.752"},
		{"Thu Dec 17 03:06:03 2026 error no fraction", "ctime", "2026-12-17 03:06:03.000"},
		{"17-Dec-2026 03:06:03.752 INFO [http-nio-8080-exec-1] c.e.Demo", "tomcat", "2026-12-17 03:06:03.752"},
		{"17-Dec-2026 03:06:03 SEVERE no millis", "tomcat", "2026-12-17 03:06:03.000"},
		{"Dec 17 03:06:03 hostname sshd[123]: Accepted", "syslog", "2026-12-17 03:06:03.000"},
		{"Dec  7 03:06:03 hostname cron: rotated", "syslog", "2026-12-07 03:06:03.000"},
		{"2026年12月17日 03:06:03,752 INFO 中文日期", "chinese", "2026-12-17 03:06:03.752"},
		{"2026年12月17日 03:06:03 INFO 无毫秒", "chinese", "2026-12-17 03:06:03.000"},
		{tEpoch10(ref), "epoch", "2026-12-17 03:06:03.000"},
		{tEpoch13(ref), "epoch", "2026-12-17 03:06:03.752"},
		{"[1794836763] bracketed epoch", "epoch", ""},
		{"1794836763,250 comma-fraction epoch", "epoch", ""},
		{"1794836763.75 dot-fraction epoch", "epoch", ""},
	}
	for _, c := range cases {
		ps, f, ok := parseAnyFormat([]byte(c.line), ref)
		if !ok {
			t.Errorf("no format matched %q", c.line)
			continue
		}
		if f.ID != c.id {
			t.Errorf("%q matched format %s, want %s", c.line, f.ID, c.id)
		}
		if c.want != "" {
			got := stampText(ps)
			if got != c.want {
				t.Errorf("%q -> %s, want %s", c.line, got, c.want)
			}
		}
	}
}

func tEpoch10(ref time.Time) string {
	t := time.Date(2026, 12, 17, 3, 6, 3, 0, time.Local)
	return formatItoa(t.Unix()) + " INFO epoch seconds"
}

func tEpoch13(ref time.Time) string {
	t := time.Date(2026, 12, 17, 3, 6, 3, 752e6, time.Local)
	return formatItoa(t.UnixMilli()) + " INFO epoch millis"
}

func TestExplicitZonesAreComparable(t *testing.T) {
	// 2026-12-17T03:06:03+08:00 == 2026-12-16T19:06:03Z
	local, _, _ := ParseClock("2026-12-17 03:06:03")
	psZ, f, ok := parseAnyFormat([]byte("2026-12-16T19:06:03Z INFO utc"), local)
	if !ok || f.ID != "iso" {
		t.Fatalf("iso Z not parsed: %v %v", f, ok)
	}
	if !psZ.t.Equal(local) {
		t.Errorf("Z stamp should equal local 03:06:03: got %v vs %v", psZ.t, local)
	}
	psOff, _, _ := parseAnyFormat([]byte("2026-12-16T19:06:03,000+08:00 check"), local)
	if !psOff.hasZone || !psOff.t.Equal(time.Date(2026, 12, 16, 11, 6, 3, 0, time.UTC)) {
		t.Errorf("offset stamp wrong: %v (utc %s)", psOff.t, psOff.t.UTC().Format(time.RFC3339))
	}
	// Apache CLF with +0800: 03:06:03+08:00 is 2026-12-16T19:06:03Z
	psClf, _, _ := parseAnyFormat([]byte("127.0.0.1 - - [17/Dec/2026:03:06:03 +0800] GET /"), local)
	if psClf.t.UTC().Format(time.RFC3339) != "2026-12-16T19:06:03Z" {
		t.Errorf("CLF stamp wrong: %v", psClf.t)
	}
}

func TestTimeOnlyFormat(t *testing.T) {
	lines := "03:05:59,999 early\n" +
		"03:06:00,000 keep start\n" +
		"\tat stack.frame(File.java:1)\n" +
		"03:06:03,752 keep mid\n" +
		"03:06:03.753 keep mid+1ms\n" +
		"03:10:00,999 keep end\n" +
		"03:10:01,000 drop\n" +
		"[03:06:10] bracketed keep\n"
	in := writeTempLog(t, lines)
	start := time.Date(2026, 12, 17, 3, 6, 0, 0, time.Local)
	end := time.Date(2026, 12, 17, 3, 10, 0, 999000000, time.Local)
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimeOnly || res.FormatID != "timeonly" {
		t.Fatalf("expected time-only format: %+v", res)
	}
	if res.KeptLines != 6 || res.RemovedLines != 2 {
		t.Errorf("kept=%d removed=%d, want 6/2; first=%s last=%s", res.KeptLines, res.RemovedLines, res.FirstKeptText, res.LastKeptText)
	}
	if res.FirstKeptText != "03:06:00.000" || res.LastKeptText != "03:06:10.000" {
		t.Errorf("boundary text wrong: %q .. %q", res.FirstKeptText, res.LastKeptText)
	}
	got := string(mustRead(t, res.OutputPath))
	if !strings.Contains(got, "\tat stack.frame(File.java:1)\n") || strings.Contains(got, "03:05:59") || strings.Contains(got, "03:10:01") {
		t.Errorf("time-only output wrong:\n%s", got)
	}
	if !strings.Contains(res.RangeNote, "没有日期") {
		t.Errorf("range note missing: %q", res.RangeNote)
	}
}

func TestTimeOnlyCrossesMidnight(t *testing.T) {
	lines := "23:30:00,000 before midnight keep\n01:15:00,000 after midnight keep\n12:00:00,000 noon drop\n22:59:59,999 drop boundary\n"
	in := writeTempLog(t, lines)
	// Start 23:00:00, end 01:30:00 -> crossing midnight: keeps [23:00..24:00) and [00:00..01:30:00.999].
	res, err := TrimLog(Options{InputPath: in,
		Start: time.Date(2026, 12, 17, 23, 0, 0, 0, time.Local), End: time.Date(2026, 12, 17, 1, 30, 0, 999000000, time.Local)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimeOnly || res.KeptLines != 2 || res.RemovedLines != 2 {
		t.Fatalf("cross-midnight wrong: kept=%d removed=%d note=%s", res.KeptLines, res.RemovedLines, res.RangeNote)
	}
	if !strings.Contains(res.RangeNote, "跨零点") {
		t.Errorf("expected cross-midnight note, got %q", res.RangeNote)
	}
	// Explicit clock bounds override any date part.
	res2, err := TrimLog(Options{InputPath: in, Start: time.Now(), End: time.Now().Add(time.Hour),
		TimeStart: time.Date(2000, 1, 1, 12, 0, 0, 0, time.Local), TimeEnd: time.Date(2000, 1, 1, 12, 0, 0, 999000000, time.Local)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res2.KeptLines != 1 {
		t.Errorf("explicit clock bounds: kept=%d", res2.KeptLines)
	}
}

// ---- each format end-to-end through TrimLog ------------------------------

func TestTrimEachFormat(t *testing.T) {
	cases := []struct {
		name, content, from, to, wantID string
		wantKept, wantRemoved             int64
	}{
		{
			name: "apache CLF with +0800 offset",
			content: "127.0.0.1 - - [17/Dec/2026:02:59:59 +0800] \"GET /old\" 200\n" +
				"127.0.0.1 - - [17/Dec/2026:03:06:03 +0800] \"GET /in\" 200\n" +
				"127.0.0.1 - - [17/Dec/2026:03:10:00 +0800] \"GET /in2\" 500\n" +
				"127.0.0.1 - - [17/Dec/2026:03:10:01 +0800] \"GET /new\" 200\n",
			from: "2026-12-17 03:00:00", to: "2026-12-17 03:10:00",
			wantID: "clf", wantKept: 2, wantRemoved: 2,
		},
		{
			name: "apache error ctime",
			content: "[Thu Dec 17 02:59:59.000000 2026] [core:error] old\n" +
				"[Thu Dec 17 03:06:03.500000 2026] [core:error] in\n" +
				"stack line belongs to previous\n" +
				"[Thu Dec 17 03:10:01.000001 2026] [core:error] new\n",
			from: "2026-12-17 03:00:00", to: "2026-12-17 03:10:01,999",
			wantID: "ctime", wantKept: 3, wantRemoved: 1,
		},
		{
			name: "tomcat juli",
			content: "17-Dec-2026 02:59:59.000 INFO old\n17-Dec-2026 03:06:03.752 INFO in\njava.lang.Exception: x\n\tat a.b(C.java:1)\n17-Dec-2026 03:10:00.000 INFO in2\n17-Dec-2026 03:11:00.000 INFO new\n",
			from: "2026-12-17 03:00:00", to: "2026-12-17 03:10:00",
			wantID: "tomcat", wantKept: 4, wantRemoved: 2,
		},
		{
			name:    "chinese date",
			content: "2026年12月17日 02:59:59 INFO 旧\n2026年12月17日 03:06:03 INFO 保留\n2026年12月17日 03:20:00 INFO 新\n",
			from:    "2026-12-17 03:00",
			to:      "2026-12-17 03:10",
			wantID:  "chinese", wantKept: 1, wantRemoved: 2,
		},
		{
			name: "syslog without year (inferred from range)",
			content: "Dec 17 02:59:59 host old\nDec 17 03:06:03 host in\nDec 17 03:10:00 host in2\nDec 17 03:10:01 host new\n",
			from: "2026-12-17 03:00:00", to: "2026-12-17 03:10:00",
			wantID: "syslog", wantKept: 2, wantRemoved: 2,
		},
		{
			name:    "epoch millis",
			content: e13("2026-12-17 02:59:59.000", "old") + "\n" + e13("2026-12-17 03:06:03.752", "in") + "\n" + e13("2026-12-17 03:10:01.000", "in2") + "\n" + e13("2026-12-17 03:10:02.000", "new") + "\n",
			from:    "2026-12-17 03:00:00", to: "2026-12-17 03:10:01,999",
			wantID:  "epoch", wantKept: 2, wantRemoved: 2,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := writeTempLog(t, c.content)
			start, end := mustRange(t, c.from, c.to)
			res, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.FormatID != c.wantID || !res.FormatDetected {
				t.Errorf("format = %s detected=%v, want %s auto", res.FormatID, res.FormatDetected, c.wantID)
			}
			if res.KeptLines != c.wantKept || res.RemovedLines != c.wantRemoved {
				t.Errorf("kept=%d removed=%d, want %d/%d\n%s", res.KeptLines, res.RemovedLines, c.wantKept, c.wantRemoved, mustRead(t, res.OutputPath))
			}
		})
	}
}

func e13(stamp, msg string) string {
	t, _ := time.ParseInLocation("2006-01-02 15:04:05.000", stamp, time.Local)
	return formatItoa(t.UnixMilli()) + " INFO " + msg
}

func formatItoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func TestSyslogYearRollover(t *testing.T) {
	content := "Dec 31 23:59:59 host end of year\nJan  1 00:00:02 host new year\nJan  1 00:00:05 host still new year\n"
	in := writeTempLog(t, content)
	start := time.Date(2026, 12, 31, 23, 59, 0, 0, time.Local)
	end := time.Date(2027, 1, 1, 0, 0, 10, 0, time.Local)
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.FormatID != "syslog" || res.KeptLines != 3 {
		t.Errorf("rollover wrong: format=%s kept=%d first=%s last=%s note=%s", res.FormatID, res.KeptLines, res.FirstKeptText, res.LastKeptText, res.RangeNote)
	}
	if res.FirstKeptText != "2026-12-31 23:59:59.000" || res.LastKeptText != "2027-01-01 00:00:05.000" {
		t.Errorf("boundary text wrong: %q .. %q", res.FirstKeptText, res.LastKeptText)
	}
}

// ---- format override & errors --------------------------------------------

func TestForcedFormatMismatchFailsCleanly(t *testing.T) {
	in := writeTempLog(t, sampleLog) // ISO sample
	start, end := mustRange(t, "2026-12-17 03:00:00", "2026-12-17 04:00:00")
	_, err := TrimLog(Options{InputPath: in, Start: start, End: end, TimeFormat: "syslog"}, nil)
	if err == nil {
		t.Fatal("forced syslog format on ISO log should fail (no ISO lines match)")
	}
	if !strings.Contains(err.Error(), "未在日志行首识别") {
		t.Errorf("error should explain the mismatch, got: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Dir(in))
	for _, e := range entries {
		if e.Name() != "app.log" {
			t.Errorf("no output/temp files should remain after failure, found %s", e.Name())
		}
	}
	if _, err := TrimLog(Options{InputPath: in, Start: start, End: end, TimeFormat: "nope"}, nil); err == nil {
		t.Error("unknown format id must fail")
	}
	// Explicit valid choice works and is reported as manual.
	res, err := TrimLog(Options{InputPath: in, Start: start, End: end, TimeFormat: "iso"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.FormatDetected || res.FormatID != "iso" {
		t.Errorf("manual format should be flagged: %+v", res)
	}
}

func TestDetectLogFormatSamples(t *testing.T) {
	ref := time.Now()
	check := func(content, wantID string, wantHits int) {
		t.Helper()
		in := writeTempLog(t, content)
		f, err := os.Open(in)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		det, err := DetectLogFormat(f, ref)
		if err != nil {
			t.Fatal(err)
		}
		if wantID == "" {
			if det.Format != nil {
				t.Errorf("expected no format, got %s", det.Format.ID)
			}
			return
		}
		if det.Format == nil || det.Format.ID != wantID {
			t.Errorf("detected %v, want %s", det.Format, wantID)
		}
		if det.BestHits != wantHits {
			t.Errorf("hits = %d, want %d (counts %v)", det.BestHits, wantHits, det.Counts)
		}
	}
	check("plain text\nmore text\n", "", 0)
	// Continuation lines of a mixed ISO log must not be counted as records.
	check("2026-12-17 03:06:03,752 INFO a\n\tat x.y(z)\njava.lang.X\n2026-12-17 03:06:04,000 INFO b\n", "iso", 2)
	check("Dec 17 03:06:03 host a\nDec 17 03:06:04 host b\n", "syslog", 2)
}

func TestLooksLikeUTF16WithoutBOM(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "u16.log")
	// "2026" in UTF-16LE without BOM: '2',0,'0',0,...
	data := []byte{'2', 0, '0', 0, '2', 0, '6', 0, '-', 0, '1', 0}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	start, end := mustRange(t, "2026-12-17 03:00:00", "2026-12-17 04:00:00")
	if _, err := TrimLog(Options{InputPath: p, Start: start, End: end}, nil); err == nil || !strings.Contains(err.Error(), "UTF-16") {
		t.Errorf("expected UTF-16 rejection, got %v", err)
	}
}
