package domain

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type parsedRRule struct {
	Freq     string
	Interval int
	Count    int
	Until    time.Time
	HasUntil bool
	ByDay    []time.Weekday
}

var rruleWeekdays = map[string]time.Weekday{
	"SU": time.Sunday,
	"MO": time.Monday,
	"TU": time.Tuesday,
	"WE": time.Wednesday,
	"TH": time.Thursday,
	"FR": time.Friday,
	"SA": time.Saturday,
}

func parseRRule(raw string) (*parsedRRule, error) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(raw)), "RRULE:"))
	if s == "" {
		return nil, nil
	}
	rule := &parsedRRule{Interval: 1}
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch k {
		case "FREQ":
			rule.Freq = v
		case "INTERVAL":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				rule.Interval = n
			}
		case "COUNT":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				rule.Count = n
			}
		case "UNTIL":
			if t, ok := parseICSDateTime(v, time.UTC); ok {
				rule.Until = t
				rule.HasUntil = true
			}
		case "BYDAY":
			for _, tok := range strings.Split(v, ",") {
				tok = strings.TrimSpace(tok)
				if len(tok) >= 2 {
					code := tok[len(tok)-2:]
					if wd, ok := rruleWeekdays[code]; ok {
						rule.ByDay = append(rule.ByDay, wd)
					}
				}
			}
		}
	}
	if rule.Freq == "" {
		return nil, fmt.Errorf("missing FREQ in rrule %q", raw)
	}
	return rule, nil
}

func parseICSDateTime(raw string, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	raw = strings.TrimSpace(raw)
	layouts := []struct {
		layout string
		utc    bool
	}{
		{"20060102T150405Z", true},
		{"20060102T150405", false},
		{"20060102", false},
		{time.RFC3339, true},
	}
	for _, l := range layouts {
		var (
			t   time.Time
			err error
		)
		if l.utc {
			t, err = time.Parse(l.layout, raw)
		} else {
			t, err = time.ParseInLocation(l.layout, raw, loc)
		}
		if err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// ExpandEventOccurrences expands a single event (including optional RRULE and EXDATEs)
// into concrete instances overlapping [windowStart, windowEnd).
func ExpandEventOccurrences(ev Event, windowStart, windowEnd time.Time, exdates []time.Time) []Event {
	if ev.Status == EventStatusCancelled {
		return nil
	}
	if strings.TrimSpace(ev.RRule) == "" {
		if overlaps(ev.StartAt, ev.EndAt, windowStart, windowEnd) {
			ev.OccurrenceID = ev.ID
			return []Event{ev}
		}
		return nil
	}
	rule, err := parseRRule(ev.RRule)
	if err != nil || rule == nil {
		if overlaps(ev.StartAt, ev.EndAt, windowStart, windowEnd) {
			ev.OccurrenceID = ev.ID
			return []Event{ev}
		}
		return nil
	}

	loc := loadLocationOrUTC(ev.Timezone)
	duration := ev.EndAt.Sub(ev.StartAt)
	if duration < 0 {
		duration = 0
	}

	exSet := make(map[int64]struct{}, len(exdates))
	for _, ex := range exdates {
		exSet[ex.UTC().Truncate(time.Minute).Unix()] = struct{}{}
	}
	isExcluded := func(start time.Time) bool {
		_, ok := exSet[start.UTC().Truncate(time.Minute).Unix()]
		return ok
	}

	const maxGenerated = 400
	var out []Event
	emitted := 0
	cursor := ev.StartAt.In(loc)

	appendIfInWindow := func(occStart time.Time) bool {
		occStartUTC := occStart.UTC()
		if rule.HasUntil && occStartUTC.After(rule.Until) {
			return false
		}
		if rule.Count > 0 && emitted >= rule.Count {
			return false
		}
		emitted++
		if !isExcluded(occStartUTC) {
			occEndUTC := occStartUTC.Add(duration)
			if overlaps(occStartUTC, occEndUTC, windowStart, windowEnd) {
				cp := ev
				cp.StartAt = occStartUTC
				cp.EndAt = occEndUTC
				cp.OccurrenceID = fmt.Sprintf("%s@%d", ev.ID, occStartUTC.Unix())
				out = append(out, cp)
			}
		}
		return len(out) < maxGenerated
	}

	switch rule.Freq {
	case "DAILY":
		for i := 0; i < 1500; i++ {
			if cursor.UTC().After(windowEnd) {
				break
			}
			if !appendIfInWindow(cursor) {
				break
			}
			cursor = cursor.AddDate(0, 0, rule.Interval)
		}
	case "WEEKLY":
		byDay := rule.ByDay
		if len(byDay) == 0 {
			byDay = []time.Weekday{cursor.Weekday()}
		}
		sort.Slice(byDay, func(i, j int) bool { return byDay[i] < byDay[j] })
		weekStart := cursor.AddDate(0, 0, -int(cursor.Weekday()))
		for w := 0; w < 300; w++ {
			if weekStart.UTC().After(windowEnd) {
				break
			}
			stop := false
			for _, wd := range byDay {
				cand := weekStart.AddDate(0, 0, int(wd))
				if cand.Before(cursor) {
					continue
				}
				if cand.UTC().After(windowEnd) {
					stop = true
					break
				}
				if !appendIfInWindow(cand) {
					stop = true
					break
				}
			}
			if stop {
				break
			}
			weekStart = weekStart.AddDate(0, 0, 7*rule.Interval)
		}
	case "MONTHLY":
		for i := 0; i < 120; i++ {
			if cursor.UTC().After(windowEnd) {
				break
			}
			if !appendIfInWindow(cursor) {
				break
			}
			cursor = cursor.AddDate(0, rule.Interval, 0)
		}
	case "YEARLY":
		for i := 0; i < 30; i++ {
			if cursor.UTC().After(windowEnd) {
				break
			}
			if !appendIfInWindow(cursor) {
				break
			}
			cursor = cursor.AddDate(rule.Interval, 0, 0)
		}
	default:
		if overlaps(ev.StartAt, ev.EndAt, windowStart, windowEnd) {
			ev.OccurrenceID = ev.ID
			return []Event{ev}
		}
	}
	return out
}

// ExpandEventsInRange expands all events in [start, end), sorts by StartAt, and annotates conflicts.
func ExpandEventsInRange(events []Event, start, end time.Time) []Event {
	out := make([]Event, 0, len(events))
	for _, ev := range events {
		out = append(out, ExpandEventOccurrences(ev, start, end, nil)...)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartAt.Equal(out[j].StartAt) {
			return out[i].StartAt.Before(out[j].StartAt)
		}
		return out[i].ID < out[j].ID
	})
	AnnotateConflicts(out)
	return out
}

// AnnotateConflicts marks timed events that overlap with any other confirmed/tentative timed event.
func AnnotateConflicts(events []Event) {
	for i := range events {
		events[i].HasConflict = false
		events[i].ConflictIDs = nil
	}
	for i := 0; i < len(events); i++ {
		if events[i].AllDay || events[i].Status == EventStatusCancelled {
			continue
		}
		for j := i + 1; j < len(events); j++ {
			if events[j].AllDay || events[j].Status == EventStatusCancelled {
				continue
			}
			if !events[j].StartAt.Before(events[i].EndAt) {
				break
			}
			if events[i].StartAt.Before(events[j].EndAt) && events[j].StartAt.Before(events[i].EndAt) {
				events[i].HasConflict = true
				events[i].ConflictIDs = append(events[i].ConflictIDs, events[j].ID)
				events[j].HasConflict = true
				events[j].ConflictIDs = append(events[j].ConflictIDs, events[i].ID)
			}
		}
	}
}

// FindConflictsForInterval returns summaries of events overlapping [start, end).
func FindConflictsForInterval(events []Event, start, end time.Time) []Event {
	expanded := ExpandEventsInRange(events, start, end)
	var conflicts []Event
	for _, ev := range expanded {
		if ev.AllDay || ev.Status == EventStatusCancelled {
			continue
		}
		if ev.StartAt.Before(end) && start.Before(ev.EndAt) {
			conflicts = append(conflicts, ev)
		}
	}
	return conflicts
}

// ComputeFreeSlots calculates open booking/free slots within [rangeStart, rangeEnd)
// taking into account busy events, weekday windows, slot duration, and buffer minutes.
func ComputeFreeSlots(
	busyEvents []Event,
	rangeStart, rangeEnd time.Time,
	durationMinutes, bufferMinutes int,
	tz string,
	windows map[string]DayWindow,
	now time.Time,
) []FreeSlot {
	if durationMinutes <= 0 {
		durationMinutes = 30
	}
	if bufferMinutes < 0 {
		bufferMinutes = 0
	}
	if len(windows) == 0 {
		windows = DefaultAvailability()
	}
	loc := loadLocationOrUTC(tz)
	expanded := ExpandEventsInRange(busyEvents, rangeStart.Add(-24*time.Hour), rangeEnd.Add(24*time.Hour))

	type span struct{ start, end time.Time }
	busy := make([]span, 0, len(expanded))
	buf := time.Duration(bufferMinutes) * time.Minute
	for _, ev := range expanded {
		if ev.Status == EventStatusCancelled {
			continue
		}
		busy = append(busy, span{
			start: ev.StartAt.Add(-buf),
			end:   ev.EndAt.Add(buf),
		})
	}

	dur := time.Duration(durationMinutes) * time.Minute
	step := dur
	if step > 30*time.Minute {
		step = 30 * time.Minute
	}

	var slots []FreeSlot
	dayCursor := time.Date(rangeStart.In(loc).Year(), rangeStart.In(loc).Month(), rangeStart.In(loc).Day(), 0, 0, 0, 0, loc)
	endLocal := rangeEnd.In(loc)

	for !dayCursor.After(endLocal) && len(slots) < 300 {
		wdKey := strconv.Itoa(int(dayCursor.Weekday()))
		win, ok := windows[wdKey]
		if ok && win.Enabled {
			sh, sm, ok1 := parseHHMM(win.Start)
			eh, em, ok2 := parseHHMM(win.End)
			if ok1 && ok2 {
				winStart := time.Date(dayCursor.Year(), dayCursor.Month(), dayCursor.Day(), sh, sm, 0, 0, loc)
				winEnd := time.Date(dayCursor.Year(), dayCursor.Month(), dayCursor.Day(), eh, em, 0, 0, loc)
				for slotStart := winStart; !slotStart.Add(dur).After(winEnd); slotStart = slotStart.Add(step) {
					sUTC := slotStart.UTC()
					eUTC := slotStart.Add(dur).UTC()
					if eUTC.Before(rangeStart) || sUTC.Before(rangeStart) || eUTC.After(rangeEnd) {
						continue
					}
					if !now.IsZero() && sUTC.Before(now) {
						continue
					}
					blocked := false
					for _, b := range busy {
						if sUTC.Before(b.end) && b.start.Before(eUTC) {
							blocked = true
							break
						}
					}
					if !blocked {
						slots = append(slots, FreeSlot{StartAt: sUTC, EndAt: eUTC})
					}
				}
			}
		}
		dayCursor = dayCursor.AddDate(0, 0, 1)
	}
	return slots
}

func parseHHMM(s string) (int, int, bool) {
	hStr, mStr, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(hStr)
	m, err2 := strconv.Atoi(mStr)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

func overlaps(aStart, aEnd, bStart, bEnd time.Time) bool {
	if bStart.IsZero() && bEnd.IsZero() {
		return true
	}
	if bStart.IsZero() {
		return aStart.Before(bEnd)
	}
	if bEnd.IsZero() {
		return aEnd.After(bStart) || aEnd.Equal(bStart)
	}
	return aStart.Before(bEnd) && (aEnd.After(bStart) || aStart.Equal(bStart))
}

func loadLocationOrUTC(tz string) *time.Location {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}
