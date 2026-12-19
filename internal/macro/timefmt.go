package macro

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// formatDuration formats a non-negative duration in compact human-readable form
// matching SillyTavern's idleDuration/timeDiff style (e.g. "30s", "5m 12s", "2h 15m", "3d 4h").
func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSec := int64(d / time.Second)
	if totalSec < 60 {
		return fmt.Sprintf("%ds", totalSec)
	}
	days := totalSec / 86400
	hours := (totalSec % 86400) / 3600
	mins := (totalSec % 3600) / 60
	secs := totalSec % 60

	if days > 0 {
		if hours > 0 {
			return fmt.Sprintf("%dd %dh", days, hours)
		}
		return fmt.Sprintf("%dd", days)
	}
	if hours > 0 {
		if mins > 0 {
			return fmt.Sprintf("%dh %dm", hours, mins)
		}
		return fmt.Sprintf("%dh", hours)
	}
	if secs > 0 {
		return fmt.Sprintf("%dm %ds", mins, secs)
	}
	return fmt.Sprintf("%dm", mins)
}

var timeParseLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04",
	"2006-01-02 15:04",
	"2006-01-02",
	"2006/01/02 15:04:05",
	"2006/01/02 15:04",
	"2006/01/02",
}

// parseMacroTime parses an ISO/date-time string or Unix timestamp (seconds or ms).
func parseMacroTime(s string, loc *time.Location) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.UTC
	}
	// Numeric Unix timestamp (seconds, or milliseconds when magnitude >= 1e12).
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n >= 1e12 || n <= -1e12 {
			return time.UnixMilli(n).In(loc), true
		}
		return time.Unix(n, 0).In(loc), true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		if math.Abs(f) >= 1e12 {
			return time.UnixMilli(int64(f)).In(loc), true
		}
		sec, frac := math.Modf(f)
		return time.Unix(int64(sec), int64(frac*1e9)).In(loc), true
	}
	for _, layout := range timeParseLayouts {
		if layout == time.RFC3339Nano || layout == time.RFC3339 || strings.Contains(layout, "Z07:00") {
			if t, err := time.Parse(layout, s); err == nil {
				return t, true
			}
		} else {
			if t, err := time.ParseInLocation(layout, s, loc); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

// formatMomentTime formats t using common moment.js / dayjs tokens without Go layout collisions.
// Bracketed substrings like [at] are emitted verbatim.
func formatMomentTime(t time.Time, format string) string {
	var b strings.Builder
	b.Grow(len(format) + 16)
	n := len(format)
	for i := 0; i < n; {
		if format[i] == '[' {
			end := strings.IndexByte(format[i+1:], ']')
			if end >= 0 {
				b.WriteString(format[i+1 : i+1+end])
				i += end + 2
				continue
			}
		}
		rest := format[i:]
		switch {
		case strings.HasPrefix(rest, "YYYY"):
			fmt.Fprintf(&b, "%04d", t.Year())
			i += 4
		case strings.HasPrefix(rest, "YY"):
			fmt.Fprintf(&b, "%02d", t.Year()%100)
			i += 2
		case strings.HasPrefix(rest, "MMMM"):
			b.WriteString(t.Month().String())
			i += 4
		case strings.HasPrefix(rest, "MMM"):
			b.WriteString(t.Month().String()[:3])
			i += 3
		case strings.HasPrefix(rest, "MM"):
			fmt.Fprintf(&b, "%02d", int(t.Month()))
			i += 2
		case rest[0] == 'M':
			b.WriteString(strconv.Itoa(int(t.Month())))
			i++
		case strings.HasPrefix(rest, "DD"):
			fmt.Fprintf(&b, "%02d", t.Day())
			i += 2
		case rest[0] == 'D':
			b.WriteString(strconv.Itoa(t.Day()))
			i++
		case strings.HasPrefix(rest, "dddd"):
			b.WriteString(t.Weekday().String())
			i += 4
		case strings.HasPrefix(rest, "ddd"):
			b.WriteString(t.Weekday().String()[:3])
			i += 3
		case strings.HasPrefix(rest, "HH"):
			fmt.Fprintf(&b, "%02d", t.Hour())
			i += 2
		case rest[0] == 'H':
			b.WriteString(strconv.Itoa(t.Hour()))
			i++
		case strings.HasPrefix(rest, "hh"):
			h := t.Hour() % 12
			if h == 0 {
				h = 12
			}
			fmt.Fprintf(&b, "%02d", h)
			i += 2
		case rest[0] == 'h':
			h := t.Hour() % 12
			if h == 0 {
				h = 12
			}
			b.WriteString(strconv.Itoa(h))
			i++
		case strings.HasPrefix(rest, "mm"):
			fmt.Fprintf(&b, "%02d", t.Minute())
			i += 2
		case rest[0] == 'm':
			b.WriteString(strconv.Itoa(t.Minute()))
			i++
		case strings.HasPrefix(rest, "ss"):
			fmt.Fprintf(&b, "%02d", t.Second())
			i += 2
		case rest[0] == 's':
			b.WriteString(strconv.Itoa(t.Second()))
			i++
		case strings.HasPrefix(rest, "ZZ"):
			b.WriteString(t.Format("-0700"))
			i += 2
		case rest[0] == 'Z':
			b.WriteString(t.Format("-07:00"))
			i++
		case rest[0] == 'A':
			if t.Hour() < 12 {
				b.WriteString("AM")
			} else {
				b.WriteString("PM")
			}
			i++
		case rest[0] == 'a':
			if t.Hour() < 12 {
				b.WriteString("am")
			} else {
				b.WriteString("pm")
			}
			i++
		case rest[0] == 'X':
			b.WriteString(strconv.FormatInt(t.Unix(), 10))
			i++
		case rest[0] == 'x':
			b.WriteString(strconv.FormatInt(t.UnixMilli(), 10))
			i++
		default:
			b.WriteByte(rest[0])
			i++
		}
	}
	return b.String()
}
