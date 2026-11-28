// Package schedule implements Gravity's bounded local recurring task runner
// (PRD v2 EXT-14b / AUTO-1). It supports both fixed duration intervals (with a
// hard 10-second minimum guard) and standard 5-field cron expressions without
// external dependencies, enforcing max_iterations (AIP-193
// SCHEDULE_LIMIT_EXCEEDED), cumulative USD spend caps, crash-safe 0600
// persistence with secret redaction, and race-free shutdown.
package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// MinInterval is the hard floor for fixed-duration schedules so a loop cannot
// spin tight against model endpoints or local tools.
const MinInterval = 10 * time.Second

// Spec is a parsed schedule cadence: either a fixed duration >= MinInterval or
// a standard 5-field cron expression (minute hour dom month dow).
type Spec struct {
	Raw      string
	IsCron   bool
	Interval time.Duration
	cron     *cronExpr
}

type cronExpr struct {
	minute  [60]bool
	hour    [24]bool
	dom     [32]bool // 1..31
	month   [13]bool // 1..12
	dow     [7]bool  // 0=Sunday..6=Saturday
	domWild bool
	dowWild bool
}

// ParseSpec parses either a Go duration string (>= 10s, e.g. "30s", "5m", "1h")
// or a standard 5-field cron expression ("*/5 * * * *", ranges, lists, steps).
func ParseSpec(raw string) (Spec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Spec{}, fmt.Errorf("schedule spec must not be empty")
	}

	fields := strings.Fields(trimmed)
	if len(fields) == 5 {
		expr, err := parseCron(fields)
		if err != nil {
			return Spec{}, fmt.Errorf("invalid cron expression %q: %w", trimmed, err)
		}
		// Reject impossible calendar combinations (e.g. Feb 31) up front using
		// a leap-year reference so Feb 29 remains valid.
		probe := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
		if _, err := expr.next(probe); err != nil {
			return Spec{}, fmt.Errorf("invalid cron expression %q: %w", trimmed, err)
		}
		return Spec{
			Raw:    strings.Join(fields, " "),
			IsCron: true,
			cron:   expr,
		}, nil
	}

	if len(fields) != 1 {
		return Spec{}, fmt.Errorf("invalid schedule spec %q: expected a duration (e.g. 30s, 5m, 1h) or 5-field cron expression", trimmed)
	}

	dur, err := time.ParseDuration(trimmed)
	if err != nil {
		return Spec{}, fmt.Errorf("invalid schedule duration %q: %w", trimmed, err)
	}
	if dur < MinInterval {
		return Spec{}, fmt.Errorf("schedule interval %s is below the minimum allowed interval of %s", dur, MinInterval)
	}
	return Spec{
		Raw:      trimmed,
		IsCron:   false,
		Interval: dur,
	}, nil
}

// Next returns the next firing time strictly after after.
func (s Spec) Next(after time.Time) (time.Time, error) {
	if !s.IsCron {
		if s.Interval < MinInterval {
			return time.Time{}, fmt.Errorf("uninitialized or sub-minimum schedule interval")
		}
		return after.Add(s.Interval), nil
	}
	if s.cron == nil {
		return time.Time{}, fmt.Errorf("uninitialized cron spec")
	}
	return s.cron.next(after)
}

func parseCron(fields []string) (*cronExpr, error) {
	expr := &cronExpr{
		domWild: fields[2] == "*",
		dowWild: fields[4] == "*",
	}
	if err := parseCronField(fields[0], 0, 59, expr.minute[:], false); err != nil {
		return nil, fmt.Errorf("minute field: %w", err)
	}
	if err := parseCronField(fields[1], 0, 23, expr.hour[:], false); err != nil {
		return nil, fmt.Errorf("hour field: %w", err)
	}
	if err := parseCronField(fields[2], 1, 31, expr.dom[:], false); err != nil {
		return nil, fmt.Errorf("day-of-month field: %w", err)
	}
	if err := parseCronField(fields[3], 1, 12, expr.month[:], false); err != nil {
		return nil, fmt.Errorf("month field: %w", err)
	}
	if err := parseCronField(fields[4], 0, 7, expr.dow[:], true); err != nil {
		return nil, fmt.Errorf("day-of-week field: %w", err)
	}
	return expr, nil
}

func parseCronField(raw string, minVal, maxVal int, dst []bool, foldSevenToZero bool) error {
	if raw == "" {
		return fmt.Errorf("empty field")
	}
	matched := false
	for _, part := range strings.Split(raw, ",") {
		if part == "" {
			return fmt.Errorf("empty list element in %q", raw)
		}
		base := part
		step := 1
		hasStep := false
		if strings.Contains(part, "/") {
			halves := strings.Split(part, "/")
			if len(halves) != 2 || halves[0] == "" || halves[1] == "" {
				return fmt.Errorf("invalid step expression %q", part)
			}
			n, err := strconv.Atoi(halves[1])
			if err != nil || n <= 0 {
				return fmt.Errorf("step must be a positive integer in %q", part)
			}
			base = halves[0]
			step = n
			hasStep = true
		}

		var start, end int
		switch {
		case base == "*":
			start, end = minVal, maxVal
			if foldSevenToZero {
				end = 6
			}
		case strings.Contains(base, "-"):
			bounds := strings.Split(base, "-")
			if len(bounds) != 2 || bounds[0] == "" || bounds[1] == "" {
				return fmt.Errorf("invalid range %q", base)
			}
			a, err1 := strconv.Atoi(bounds[0])
			b, err2 := strconv.Atoi(bounds[1])
			if err1 != nil || err2 != nil {
				return fmt.Errorf("non-numeric range %q", base)
			}
			if a < minVal || a > maxVal || b < minVal || b > maxVal || a > b {
				return fmt.Errorf("range %q out of bounds [%d..%d]", base, minVal, maxVal)
			}
			start, end = a, b
		default:
			v, err := strconv.Atoi(base)
			if err != nil {
				return fmt.Errorf("non-numeric value %q", base)
			}
			if v < minVal || v > maxVal {
				return fmt.Errorf("value %d out of bounds [%d..%d]", v, minVal, maxVal)
			}
			start = v
			if hasStep {
				end = maxVal
				if foldSevenToZero {
					end = 6
				}
			} else {
				end = v
			}
		}

		for v := start; v <= end; v += step {
			idx := v
			if foldSevenToZero && idx == 7 {
				idx = 0
			}
			if idx >= 0 && idx < len(dst) {
				dst[idx] = true
				matched = true
			}
		}
	}
	if !matched {
		return fmt.Errorf("field %q matched no values", raw)
	}
	return nil
}

func (c *cronExpr) dayMatches(t time.Time) bool {
	domOK := c.dom[t.Day()]
	dowOK := c.dow[int(t.Weekday())]
	// Standard Vixie cron semantics: when both DOM and DOW are explicitly
	// restricted, either match satisfies the day predicate.
	if !c.domWild && !c.dowWild {
		return domOK || dowOK
	}
	return domOK && dowOK
}

func (c *cronExpr) next(after time.Time) (time.Time, error) {
	loc := after.Location()
	// Start at the next whole minute strictly after `after`.
	// Search up to 8 years so leap-day schedules cross century non-leap gaps
	// (e.g. 2096 -> 2104).
	t := time.Date(after.Year(), after.Month(), after.Day(), after.Hour(), after.Minute(), 0, 0, loc).Add(time.Minute)
	limit := after.AddDate(8, 0, 0)

	for !t.After(limit) {
		if !c.month[int(t.Month())] {
			next := time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
			if !next.After(t) {
				next = t.AddDate(0, 1, 0)
			}
			t = next
			continue
		}
		if !c.dayMatches(t) {
			next := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
			if !next.After(t) {
				next = t.Add(24 * time.Hour)
			}
			t = next
			continue
		}
		if !c.hour[t.Hour()] {
			next := time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc)
			if !next.After(t) {
				next = t.Add(time.Hour)
			}
			t = next
			continue
		}
		if !c.minute[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}
	return time.Time{}, fmt.Errorf("cron expression has no matching time within 8 years")
}
