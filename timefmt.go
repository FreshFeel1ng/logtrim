// Time parsing for LogTrim.
//
// LogTrim works with two kinds of time values:
//
//   - The range the user typed in the window. It is always local wall-clock
//     time without a zone, written in one of several friendly layouts
//     (dash or slash dates, optional seconds / milliseconds, date only, ...).
//   - Timestamps found at the start of a log line. Logs in the wild use many
//     layouts; each supported one lives in the formats table below. The right
//     format is auto-detected from a sample of the file, or can be forced by
//     the user.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Display / naming layouts. Wall-clock values are always carried in time.Local.
const (
	userLayout  = "2006-01-02 15:04:05"
	shownLayout = "2006-01-02 15:04:05,000"
	textLayout  = "2006-01-02 15:04:05.000"
	clockLayout = "15:04:05.000"
)

// timePrecision tells how much of a unit the user actually wrote, so that an
// end bound without seconds/milliseconds can cover the whole unit.
type timePrecision uint8

const (
	precNano timePrecision = iota // explicit fractional seconds, exact value
	precSecond
	precMinute
	precDay
)

// ---------------------------------------------------------------------------
// User range input
// ---------------------------------------------------------------------------

var (
	reUserDateTime = regexp.MustCompile(`^(\d{4})[-/.年](\d{1,2})[-/.月](\d{1,2})日?[ T]+(\d{1,2}):(\d{2})(?::(\d{2})(?:[.,](\d{1,9}))?)?$`)
	reUserDate     = regexp.MustCompile(`^(\d{4})[-/.年](\d{1,2})[-/.月](\d{1,2})日?$`)
)

const userTimeHint = "时间格式应为 YYYY-MM-DD HH:MM:SS（如 2026-12-17 03:00:00），也支持 2026/12/17 03:00、2026-12-17T03:00:00、带毫秒 ,752 或 .752，以及只写日期 2026-12-17"

// ParseClock parses a user supplied local wall-clock value. Accepted forms:
//
//	2026-12-17 03:00:00          (also with 'T', '/', '.', or 年月日 separators)
//	2026-12-17 03:00:00,752      (a dot is accepted too)
//	2026-12-17 03:00             (seconds omitted)
//	2026-12-17                   (date only)
func ParseClock(s string) (time.Time, timePrecision, error) {
	s = strings.TrimSpace(s)
	if m := reUserDateTime.FindStringSubmatch(s); m != nil {
		return buildUserTime(m, s)
	}
	if m := reUserDate.FindStringSubmatch(s); m != nil {
		year, _ := strconv.Atoi(m[1])
		month, _ := strconv.Atoi(m[2])
		day, _ := strconv.Atoi(m[3])
		t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.Local)
		if t.Year() != year || int(t.Month()) != month || t.Day() != day {
			return time.Time{}, precDay, fmt.Errorf("日期不存在：%s", s)
		}
		return t, precDay, nil
	}
	return time.Time{}, precDay, errors.New(userTimeHint)
}

func buildUserTime(m []string, raw string) (time.Time, timePrecision, error) {
	year, _ := strconv.Atoi(m[1])
	month, _ := strconv.Atoi(m[2])
	day, _ := strconv.Atoi(m[3])
	hour, _ := strconv.Atoi(m[4])
	minute, _ := strconv.Atoi(m[5])
	second := 0
	hasSecond := m[6] != ""
	if hasSecond {
		second, _ = strconv.Atoi(m[6])
	}
	if hour > 23 || minute > 59 || second > 59 {
		return time.Time{}, precDay, fmt.Errorf("时间超出范围：%s", raw)
	}
	ns := 0
	prec := precMinute
	if hasSecond {
		prec = precSecond
	}
	if m[7] != "" {
		ns = fractionNanos(m[7])
		prec = precNano
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, ns, time.Local)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return time.Time{}, precDay, fmt.Errorf("日期不存在：%s", raw)
	}
	return t, prec, nil
}

// ParseRange parses the start and end bounds from the UI.
//
// Both bounds are inclusive. The start begins at the earliest moment of what
// the user wrote (a date means 00:00:00.000). The end covers the whole unit
// when no explicit fraction was given: "03:10" ends at 03:10:59.999999999,
// "03:10:05" at 03:10:05.999999999, "2026-12-17" at the last instant of that
// day. Writing a fraction (",500") makes the bound exact.
func ParseRange(startText, endText string) (start, end time.Time, err error) {
	if strings.TrimSpace(startText) == "" {
		return start, end, errors.New("请填写开始时间，例如 2026-12-17 03:00:00（也可以只写日期 2026-12-17）")
	}
	if strings.TrimSpace(endText) == "" {
		return start, end, errors.New("请填写结束时间，例如 2026-12-17 04:00:00（也可以只写日期 2026-12-17）")
	}
	start, _, err = ParseClock(startText)
	if err != nil {
		return start, end, fmt.Errorf("开始时间不正确：%v", err)
	}
	end, prec, err := ParseClock(endText)
	if err != nil {
		return start, end, fmt.Errorf("结束时间不正确：%v", err)
	}
	switch prec {
	case precSecond:
		end = end.Add(time.Second - time.Nanosecond)
	case precMinute:
		end = end.Add(time.Minute - time.Nanosecond)
	case precDay:
		y, mo, d := end.Date()
		end = time.Date(y, mo, d, 0, 0, 0, 0, time.Local).Add(24*time.Hour - time.Nanosecond)
	case precNano:
		// exact boundary as typed
	}
	if start.After(end) {
		return start, end, errors.New("开始时间不能晚于结束时间")
	}
	return start, end, nil
}

// ---------------------------------------------------------------------------
// Log line timestamps
// ---------------------------------------------------------------------------

// parsedStamp is one timestamp read from a log line.
//
// For formats with a date, t is the instant of the record: timestamps with an
// explicit zone (e.g. ISO "Z" or "+08:00") are converted from that offset,
// timestamps without a zone are interpreted as local wall-clock time.
// For time-only formats (t.timeOnly) there is no date at all; clockNS holds
// the nanoseconds since midnight and comparison uses clock time only.
type parsedStamp struct {
	t          time.Time
	timeOnly   bool
	clockNS    int64
	hasZone    bool
	yearInfer  bool
	rawSeconds bool
}

// LogFormat describes one recognized timestamp layout.
type LogFormat struct {
	ID      string
	Name    string
	Example string
	parse   func(line []byte, ref time.Time) (parsedStamp, bool)
}

var monthAbbr = map[string]time.Month{
	"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
	"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August,
	"sep": time.September, "oct": time.October, "nov": time.November, "dec": time.December,
}

func parseMonthName(b []byte) (time.Month, bool) {
	if len(b) != 3 {
		return 0, false
	}
	m, ok := monthAbbr[strings.ToLower(string(b))]
	return m, ok
}

// fractionNanos turns up to nine fractional digits into nanoseconds.
func fractionNanos(digits string) int {
	n := 0
	for i := 0; i < len(digits); i++ {
		n = n*10 + int(digits[i]-'0')
	}
	for i := len(digits); i < 9; i++ {
		n *= 10
	}
	return n
}

// parseOffset parses "Z", "+08:00", "+0800", or "-05:30" into seconds east of UTC.
func parseOffset(b []byte) (int, bool) {
	if len(b) == 1 && (b[0] == 'Z' || b[0] == 'z') {
		return 0, true
	}
	if len(b) < 5 || (b[0] != '+' && b[0] != '-') {
		return 0, false
	}
	sign := 1
	if b[0] == '-' {
		sign = -1
	}
	rest := b[1:]
	var hh, mm int
	var err error
	switch len(rest) {
	case 4: // HHMM
		hh, err = strconv.Atoi(string(rest[:2]))
		if err != nil {
			return 0, false
		}
		mm, err = strconv.Atoi(string(rest[2:]))
	case 5: // HH:MM
		if rest[2] != ':' {
			return 0, false
		}
		hh, err = strconv.Atoi(string(rest[:2]))
		if err != nil {
			return 0, false
		}
		mm, err = strconv.Atoi(string(rest[3:]))
	default:
		return 0, false
	}
	if err != nil || hh > 23 || mm > 59 {
		return 0, false
	}
	return sign * (hh*3600 + mm*60), true
}

func validDateTime(year, month, day, hour, minute, second int) bool {
	if year < 1 || year > 9999 || month < 1 || month > 12 || day < 1 || day > 31 || hour < 0 || hour > 23 || minute < 0 || minute > 59 || second < 0 || second > 59 {
		return false
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC)
	return t.Year() == year && int(t.Month()) == month && t.Day() == day
}

func atoi(b []byte) int {
	n := 0
	for _, c := range b {
		n = n*10 + int(c-'0')
	}
	return n
}

// delimiterOK reports whether the bytes following a matched timestamp look
// like a separator rather than the continuation of a malformed time
// (e.g. "03:06:3" or "03:06:03.123abc").
func delimiterOK(rest []byte) bool {
	if len(rest) == 0 {
		return true
	}
	c := rest[0]
	switch {
	case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		return false
	case c == ':':
		return false
	case c == ',' || c == '.':
		// A fraction must be digits; "03:06:03,abc" is far more likely to be a
		// delimiter before a level name, so non-digit after the separator is fine.
		return !(len(rest) > 1 && rest[1] >= '0' && rest[1] <= '9')
	}
	return true
}

// --- ISO-like: 2026-12-17 03:06:03,752 / ISO T / slash or dot dates / zone ---

var reISO = regexp.MustCompile(`^\[?(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})[T ](\d{1,2}):(\d{2})(?::(\d{2})(?:[.,](\d{1,9}))?)?(?:[ \t]?(Z|z|[+-]\d{2}:?\d{2}))?\]?`)

func parseISO(line []byte, _ time.Time) (parsedStamp, bool) {
	idx := reISO.FindSubmatchIndex(line)
	if idx == nil || !delimiterOK(line[idx[1]:]) {
		return parsedStamp{}, false
	}
	g := func(n int) []byte {
		if idx[2*n] < 0 {
			return nil
		}
		return line[idx[2*n]:idx[2*n+1]]
	}
	year := atoi(g(1))
	month := atoi(g(2))
	day := atoi(g(3))
	hour := atoi(g(4))
	minute := atoi(g(5))
	second := 0
	if s := g(6); s != nil {
		second = atoi(s)
	}
	if !validDateTime(year, month, day, hour, minute, second) {
		return parsedStamp{}, false
	}
	ns := 0
	if f := g(7); f != nil {
		ns = fractionNanos(string(f))
	}
	loc := time.Local
	hasZone := false
	if z := g(8); z != nil {
		off, ok := parseOffset(z)
		if !ok {
			return parsedStamp{}, false
		}
		loc = time.FixedZone("", off)
		hasZone = true
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, ns, loc)
	return parsedStamp{t: t, hasZone: hasZone}, true
}

// --- Apache / Nginx common log: 17/Dec/2026:03:06:03 +0800 ---

// Accept real-world access logs where the bracketed timestamp is preceded by
// a few whitespace-separated fields (client address, ident, user, ...).
var reCLF = regexp.MustCompile(`^(?:[^\s\[\]]+\s+){0,4}\[?(\d{1,2})/([A-Za-z]{3})/(\d{4}):(\d{2}):(\d{2}):(\d{2}) ([+-]\d{4})\]?`)

func parseCLF(line []byte, _ time.Time) (parsedStamp, bool) {
	idx := reCLF.FindSubmatchIndex(line)
	if idx == nil || !delimiterOK(line[idx[1]:]) {
		return parsedStamp{}, false
	}
	m := reCLF.FindSubmatch(line)
	mon, ok := parseMonthName(m[2])
	if !ok {
		return parsedStamp{}, false
	}
	day, year := atoi(m[1]), atoi(m[3])
	hour, minute, second := atoi(m[4]), atoi(m[5]), atoi(m[6])
	if !validDateTime(year, int(mon), day, hour, minute, second) {
		return parsedStamp{}, false
	}
	off, ok := parseOffset(m[7])
	if !ok {
		return parsedStamp{}, false
	}
	t := time.Date(year, mon, day, hour, minute, second, 0, time.FixedZone("", off))
	return parsedStamp{t: t, hasZone: true}, true
}

// --- Apache error log (ctime): [Thu Dec 17 03:06:03.752000 2026] ---

var reCtime = regexp.MustCompile(`^\[?(Mon|Tue|Wed|Thu|Fri|Sat|Sun) ([A-Za-z]{3}) +(\d{1,2}) (\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))? (\d{4})\]?`)

func parseCtime(line []byte, _ time.Time) (parsedStamp, bool) {
	idx := reCtime.FindSubmatchIndex(line)
	if idx == nil || !delimiterOK(line[idx[1]:]) {
		return parsedStamp{}, false
	}
	m := reCtime.FindSubmatch(line)
	mon, ok := parseMonthName(m[2])
	if !ok {
		return parsedStamp{}, false
	}
	day := atoi(m[3])
	hour, minute, second := atoi(m[4]), atoi(m[5]), atoi(m[6])
	year := atoi(m[8])
	if !validDateTime(year, int(mon), day, hour, minute, second) {
		return parsedStamp{}, false
	}
	ns := 0
	if len(m[7]) > 0 {
		ns = fractionNanos(string(m[7]))
	}
	t := time.Date(year, mon, day, hour, minute, second, ns, time.Local)
	return parsedStamp{t: t}, true
}

// --- Tomcat / JULI: 17-Dec-2026 03:06:03.752 ---

var reTomcat = regexp.MustCompile(`^\[?(\d{1,2})-([A-Za-z]{3})-(\d{4}) (\d{2}):(\d{2}):(\d{2})(?:[.,](\d{1,9}))?\]?`)

func parseTomcat(line []byte, _ time.Time) (parsedStamp, bool) {
	idx := reTomcat.FindSubmatchIndex(line)
	if idx == nil || !delimiterOK(line[idx[1]:]) {
		return parsedStamp{}, false
	}
	m := reTomcat.FindSubmatch(line)
	mon, ok := parseMonthName(m[2])
	if !ok {
		return parsedStamp{}, false
	}
	day, year := atoi(m[1]), atoi(m[3])
	hour, minute, second := atoi(m[4]), atoi(m[5]), atoi(m[6])
	if !validDateTime(year, int(mon), day, hour, minute, second) {
		return parsedStamp{}, false
	}
	ns := 0
	if len(m[7]) > 0 {
		ns = fractionNanos(string(m[7]))
	}
	t := time.Date(year, mon, day, hour, minute, second, ns, time.Local)
	return parsedStamp{t: t}, true
}

// --- BSD syslog: Dec 17 03:06:03 (no year) ---

var reSyslog = regexp.MustCompile(`^([A-Z][a-z]{2}) +(\d{1,2}) (\d{2}):(\d{2}):(\d{2})`)

// nearestYear picks the year (around ref) that puts the dateless stamp
// closest to ref; e.g. a range starting 2026-12-31 still maps "Jan  1" to 2027.
func nearestYear(mon time.Month, day, hour, minute, second int, loc *time.Location, ref time.Time) (time.Time, bool) {
	if ref.IsZero() {
		ref = time.Now()
	}
	best := time.Time{}
	var bestDist time.Duration
	for _, y := range []int{ref.Year() - 1, ref.Year(), ref.Year() + 1} {
		if day > 31 {
			continue
		}
		t := time.Date(y, mon, day, hour, minute, second, 0, loc)
		if int(t.Month()) != int(mon) || t.Day() != day {
			continue // e.g. Feb 29 in a non-leap year
		}
		dist := t.Sub(ref)
		if dist < 0 {
			dist = -dist
		}
		if best.IsZero() || dist < bestDist {
			best, bestDist = t, dist
		}
	}
	return best, !best.IsZero()
}

func parseSyslog(line []byte, ref time.Time) (parsedStamp, bool) {
	idx := reSyslog.FindSubmatchIndex(line)
	if idx == nil || !delimiterOK(line[idx[1]:]) {
		return parsedStamp{}, false
	}
	m := reSyslog.FindSubmatch(line)
	if m == nil {
		return parsedStamp{}, false
	}
	mon, ok := parseMonthName(m[1])
	if !ok {
		return parsedStamp{}, false
	}
	day := atoi(m[2])
	hour, minute, second := atoi(m[3]), atoi(m[4]), atoi(m[5])
	if hour > 23 || minute > 59 || second > 59 || day < 1 || day > 31 {
		return parsedStamp{}, false
	}
	t, ok := nearestYear(mon, day, hour, minute, second, time.Local, ref)
	if !ok {
		return parsedStamp{}, false
	}
	return parsedStamp{t: t, yearInfer: true}, true
}

// --- Chinese date: 2026年12月17日 03:06:03 ---

var reChinese = regexp.MustCompile(`^(\d{4})年(\d{1,2})月(\d{1,2})日[ \t]*(\d{1,2})[:：](\d{2})(?:[:：](\d{2})(?:[.,](\d{1,9}))?)?`)

func parseChinese(line []byte, _ time.Time) (parsedStamp, bool) {
	idx := reChinese.FindSubmatchIndex(line)
	if idx == nil || !delimiterOK(line[idx[1]:]) {
		return parsedStamp{}, false
	}
	m := reChinese.FindSubmatch(line)
	if m == nil {
		return parsedStamp{}, false
	}
	year, month, day := atoi(m[1]), atoi(m[2]), atoi(m[3])
	hour, minute := atoi(m[4]), atoi(m[5])
	second := 0
	if len(m[6]) > 0 {
		second = atoi(m[6])
	}
	if !validDateTime(year, month, day, hour, minute, second) {
		return parsedStamp{}, false
	}
	ns := 0
	if len(m[7]) > 0 {
		ns = fractionNanos(string(m[7]))
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, ns, time.Local)
	return parsedStamp{t: t}, true
}

// --- Unix epoch: 10-digit seconds or 13-digit milliseconds ---

var reEpoch = regexp.MustCompile(`^\[?(\d{10}|\d{13})(?:[.,](\d{1,9}))?\]?(?:\b|$)`)

func parseEpoch(line []byte, _ time.Time) (parsedStamp, bool) {
	idx := reEpoch.FindSubmatchIndex(line)
	if idx == nil || !delimiterOK(line[idx[1]:]) {
		return parsedStamp{}, false
	}
	m := reEpoch.FindSubmatch(line)
	if m == nil {
		return parsedStamp{}, false
	}
	var sec, nsec int64
	switch len(m[1]) {
	case 10:
		sec = int64(atoi(m[1]))
		if len(m[2]) > 0 {
			nsec = int64(fractionNanos(string(m[2])))
		}
	case 13:
		if len(m[2]) > 0 {
			return parsedStamp{}, false // fraction only makes sense for seconds
		}
		ms := int64(atoi(m[1]))
		sec, nsec = ms/1000, (ms%1000)*1e6
	}
	// Only accept values that look like dates a person would log: 2000-01-01 .. 2100-01-01.
	if sec < 946684800 || sec > 4102444800 {
		return parsedStamp{}, false
	}
	t := time.Unix(sec, nsec).In(time.FixedZone("", 0))
	return parsedStamp{t: t, hasZone: true}, true
}

// --- Time only: 03:06:03,752 / 03:06:03.752 / [03:06:03] ---

var reTimeOnly = regexp.MustCompile(`^\[?(\d{2}):(\d{2}):(\d{2})(?:[.,](\d{1,9}))?\]?`)

func parseTimeOnly(line []byte, _ time.Time) (parsedStamp, bool) {
	idx := reTimeOnly.FindSubmatchIndex(line)
	if idx == nil || !delimiterOK(line[idx[1]:]) {
		return parsedStamp{}, false
	}
	m := reTimeOnly.FindSubmatch(line)
	if m == nil {
		return parsedStamp{}, false
	}
	hour, minute, second := atoi(m[1]), atoi(m[2]), atoi(m[3])
	if hour > 23 || minute > 59 || second > 59 {
		return parsedStamp{}, false
	}
	ns := 0
	if len(m[4]) > 0 {
		ns = fractionNanos(string(m[4]))
	}
	clock := int64((hour*3600+minute*60+second))*1e9 + int64(ns)
	return parsedStamp{timeOnly: true, clockNS: clock}, true
}

// logFormats is ordered from most specific to least specific; when two
// formats tie during auto-detection the earlier one wins.
var logFormats = []*LogFormat{
	{ID: "iso", Name: "通用日期时间（ISO / Logback / Spring / nginx error）", Example: "2026-12-17 03:06:03,752", parse: parseISO},
	{ID: "clf", Name: "Apache / Nginx 访问日志（dd/MMM/yyyy:HH:mm:ss ±zzzz）", Example: "17/Dec/2026:03:06:03 +0800", parse: parseCLF},
	{ID: "ctime", Name: "Apache error / ctime（Thu Dec 17 03:06:03 2026）", Example: "Thu Dec 17 03:06:03.752000 2026", parse: parseCtime},
	{ID: "tomcat", Name: "Tomcat / JULI（dd-MMM-yyyy HH:mm:ss.SSS）", Example: "17-Dec-2026 03:06:03.752", parse: parseTomcat},
	{ID: "syslog", Name: "BSD syslog（无年份，按所选时间推算）", Example: "Dec 17 03:06:03", parse: parseSyslog},
	{ID: "chinese", Name: "中文日期（YYYY年MM月DD日 HH:mm:ss）", Example: "2026年12月17日 03:06:03", parse: parseChinese},
	{ID: "epoch", Name: "Unix 时间戳（10 位秒 / 13 位毫秒）", Example: "1794827163752", parse: parseEpoch},
	{ID: "timeonly", Name: "仅时间（时:分:秒，无日期）", Example: "03:06:03,752", parse: parseTimeOnly},
}

func findFormat(id string) *LogFormat {
	for _, f := range logFormats {
		if f.ID == id {
			return f
		}
	}
	return nil
}

// parseLineWithFormat parses one line, ignoring a UTF-8 BOM on the first line.
func parseLineWithFormat(f *LogFormat, line []byte, ref time.Time) (parsedStamp, bool) {
	if len(line) >= 3 && line[0] == 0xEF && line[1] == 0xBB && line[2] == 0xBF {
		line = line[3:]
	}
	return f.parse(line, ref)
}

// ParseLogTimestamp auto-detects the format on a single line. It is a
// convenience for tests and tools; the trimmer detects one format for the
// whole file so continuation lines are never mistaken for records.
func ParseLogTimestamp(line []byte) (time.Time, bool) {
	ps, f, ok := parseAnyFormat(line, time.Now())
	if !ok {
		return time.Time{}, false
	}
	return stampDisplayTime(ps, f), true
}

func parseAnyFormat(line []byte, ref time.Time) (parsedStamp, *LogFormat, bool) {
	for _, f := range logFormats {
		if ps, ok := parseLineWithFormat(f, line, ref); ok {
			return ps, f, true
		}
	}
	return parsedStamp{}, nil, false
}

func clockNanos(t time.Time) int64 {
	h, m, s := t.Clock()
	return int64(h*3600+m*60+s)*1e9 + int64(t.Nanosecond())
}

// stampInRange reports whether a stamp falls inside the inclusive range.
func stampInRange(ps parsedStamp, start, end time.Time) bool {
	if ps.timeOnly {
		// A log with clock times only cannot be pinned to a date. Compare it
		// against the time of day of the selected bounds; a range of a full
		// day or longer keeps every record.
		if end.Sub(start) >= 24*time.Hour {
			return true
		}
		sClock, eClock := clockNanos(start.In(time.Local)), clockNanos(end.In(time.Local))
		if sClock <= eClock {
			return ps.clockNS >= sClock && ps.clockNS <= eClock
		}
		// Range crosses midnight (e.g. 23:00 -> 01:00).
		return ps.clockNS >= sClock || ps.clockNS <= eClock
	}
	return !ps.t.Before(start) && !ps.t.After(end)
}

// stampDisplayTime returns the stamp in local time for display; time-only
// stamps have no meaningful date and yield the zero time.
func stampDisplayTime(ps parsedStamp, _ *LogFormat) time.Time {
	if ps.timeOnly {
		return time.Time{}
	}
	return ps.t.In(time.Local)
}

// formatClockNS renders nanoseconds since midnight as HH:MM:SS.mmm.
func formatClockNS(ns int64) string {
	if ns < 0 {
		ns = 0
	}
	total := ns / int64(time.Second)
	ms := (ns % int64(time.Second)) / int64(time.Millisecond)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, ms)
}

// stampText is how a kept boundary timestamp is shown in the result card.
func stampText(ps parsedStamp) string {
	if ps.timeOnly {
		return formatClockNS(ps.clockNS)
	}
	return ps.t.In(time.Local).Format(textLayout)
}

// ---------------------------------------------------------------------------
// Format auto-detection
// ---------------------------------------------------------------------------

const (
	detectSampleBytes = 4 << 20 // inspect at most the first 4 MiB
	detectSampleLines = 20000   // ... and at most this many lines
)

// FmtScore is one candidate's match count in the sampled lines.
type FmtScore struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

// DetectResult reports which log timestamp formats were found in a sample.
type DetectResult struct {
	Format   *LogFormat
	Counts   map[string]int
	Sampled  int
	BestHits int
}

// DetectLogFormat samples the start of r (which must be seekable) and picks
// the timestamp layout that explains the most lines. ref is used to infer the
// year of year-less formats. The reader is rewound to its previous offset.
func DetectLogFormat(r io.ReadSeeker, ref time.Time) (*DetectResult, error) {
	startPos, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	defer r.Seek(startPos, io.SeekStart) //nolint:errcheck

	limited := io.LimitReader(r, detectSampleBytes)
	reader := bufio.NewReaderSize(limited, 256<<10)
	counts := make(map[string]int, len(logFormats))
	res := &DetectResult{Counts: counts}
	for res.Sampled < detectSampleLines {
		line, rerr := reader.ReadBytes('\n')
		if len(line) == 0 {
			break
		}
		res.Sampled++
		for _, f := range logFormats {
			if _, ok := parseLineWithFormat(f, line, ref); ok {
				counts[f.ID]++
			}
		}
		if rerr != nil {
			break
		}
	}
	for _, f := range logFormats {
		if c := counts[f.ID]; c > res.BestHits {
			res.BestHits = c
			res.Format = f
		}
	}
	return res, nil
}

// SupportedFormats returns a copy of the format table for UIs and docs.
func SupportedFormats() []*LogFormat {
	out := make([]*LogFormat, len(logFormats))
	copy(out, logFormats)
	return out
}

var _ = os.ErrNotExist
