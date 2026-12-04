//go:build windows

package core

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"goampp/internal/config"
)

// Pure schedule logic: when is the stack meant to run? No I/O here, so it
// is easy to test; schedule.go drives the services from it.

// ScheduleDayKeys are the stored day names, Monday first, as shown in the UI.
var ScheduleDayKeys = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

const (
	defaultScheduleStart = "08:00"
	defaultScheduleStop  = "18:00"
)

// withScheduleDefaults fills an empty schedule with Monday-Friday,
// 08:00-18:00, so the page has sensible values the first time it opens.
func withScheduleDefaults(s config.StackSchedule) config.StackSchedule {
	if s.Days == nil {
		s.Days = append([]string(nil), ScheduleDayKeys[:5]...)
	}
	if s.Start == "" {
		s.Start = defaultScheduleStart
	}
	if s.Stop == "" {
		s.Stop = defaultScheduleStop
	}
	return s
}

// parseClock turns "HH:MM" into minutes after midnight.
func parseClock(s string) (int, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return 0, fmt.Errorf("time %q is not HH:MM", s)
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, fmt.Errorf("time %q is not HH:MM", s)
	}
	return hh*60 + mm, nil
}

func dayKey(d time.Weekday) string {
	return ScheduleDayKeys[(int(d)+6)%7] // time.Sunday is 0
}

// validateSchedule reports a problem with an enabled schedule.
func validateSchedule(s config.StackSchedule) error {
	start, err := parseClock(s.Start)
	if err != nil {
		return err
	}
	stop, err := parseClock(s.Stop)
	if err != nil {
		return err
	}
	if start == stop {
		return fmt.Errorf("start and stop time are the same")
	}
	if s.Enabled && len(s.Days) == 0 {
		return fmt.Errorf("choose at least one day")
	}
	for _, d := range s.Days {
		if !slices.Contains(ScheduleDayKeys, d) {
			return fmt.Errorf("unknown day %q", d)
		}
	}
	return nil
}

// scheduleActive reports whether the stack is meant to run at t. A window
// whose stop time is earlier than its start time belongs to the day it
// starts on and ends the next morning.
func scheduleActive(s config.StackSchedule, t time.Time) bool {
	start, err1 := parseClock(s.Start)
	stop, err2 := parseClock(s.Stop)
	if err1 != nil || err2 != nil || start == stop {
		return false
	}
	now := t.Hour()*60 + t.Minute()
	today := slices.Contains(s.Days, dayKey(t.Weekday()))
	if start < stop {
		return today && now >= start && now < stop
	}
	yesterday := slices.Contains(s.Days, dayKey(t.AddDate(0, 0, -1).Weekday()))
	return (today && now >= start) || (yesterday && now < stop)
}

// nextScheduleChange finds the next minute at which scheduleActive flips,
// looking up to eight days ahead. starts reports whether that change starts
// the stack (true) or stops it (false).
func nextScheduleChange(s config.StackSchedule, t time.Time) (at time.Time, starts bool, ok bool) {
	cur := t.Truncate(time.Minute)
	was := scheduleActive(s, cur)
	for i := 1; i <= 8*24*60; i++ {
		next := cur.Add(time.Duration(i) * time.Minute)
		if now := scheduleActive(s, next); now != was {
			return next, now, true
		}
	}
	return time.Time{}, false, false
}

// describeNextChange renders "start on Mon at 08:00" style text, using
// "today" and "tomorrow" where they apply.
func describeNextChange(at time.Time, starts bool, now time.Time) string {
	verb := "stops"
	if starts {
		verb = "starts"
	}
	day := at.Format("Mon")
	switch {
	case sameDay(at, now):
		day = "today"
	case sameDay(at, now.AddDate(0, 0, 1)):
		day = "tomorrow"
	}
	return fmt.Sprintf("The stack %s %s at %s", verb, day, at.Format("15:04"))
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}
