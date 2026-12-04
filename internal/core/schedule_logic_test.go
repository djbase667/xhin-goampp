//go:build windows

package core

import (
	"testing"
	"time"

	"goampp/internal/config"
)

// 2026-12-07 is a Monday.
func at(day int, hhmm string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", "2026-12-"+twoDigits(day)+" "+hhmm, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func twoDigits(n int) string {
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func TestScheduleActiveDaytime(t *testing.T) {
	s := config.StackSchedule{Enabled: true, Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "08:00", Stop: "18:00"}
	cases := []struct {
		when time.Time
		want bool
	}{
		{at(7, "07:59"), false},
		{at(7, "08:00"), true},
		{at(7, "17:59"), true},
		{at(7, "18:00"), false},
		{at(12, "12:00"), false}, // Saturday
		{at(13, "12:00"), false}, // Sunday
		{at(11, "12:00"), true},  // Friday
	}
	for _, c := range cases {
		if got := scheduleActive(s, c.when); got != c.want {
			t.Errorf("%s: active = %v, want %v", c.when.Format("Mon 15:04"), got, c.want)
		}
	}
}

// A night window belongs to the day it starts on.
func TestScheduleActiveOvernight(t *testing.T) {
	s := config.StackSchedule{Enabled: true, Days: []string{"fri"}, Start: "22:00", Stop: "02:00"}
	cases := []struct {
		when time.Time
		want bool
	}{
		{at(11, "21:59"), false}, // Friday evening, before
		{at(11, "22:00"), true},
		{at(12, "01:59"), true}, // Saturday early morning, still Friday's window
		{at(12, "02:00"), false},
		{at(12, "22:30"), false}, // Saturday night is not ticked
		{at(11, "01:00"), false}, // Friday early morning: Thursday is not ticked
	}
	for _, c := range cases {
		if got := scheduleActive(s, c.when); got != c.want {
			t.Errorf("%s: active = %v, want %v", c.when.Format("Mon 15:04"), got, c.want)
		}
	}
}

func TestNextScheduleChange(t *testing.T) {
	s := config.StackSchedule{Enabled: true, Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "08:00", Stop: "18:00"}

	next, starts, ok := nextScheduleChange(s, at(7, "10:17"))
	if !ok || starts || !next.Equal(at(7, "18:00")) {
		t.Fatalf("Mon 10:17 -> %v starts=%v ok=%v, want stop Mon 18:00", next, starts, ok)
	}
	next, starts, ok = nextScheduleChange(s, at(11, "19:00")) // Friday evening
	if !ok || !starts || !next.Equal(at(14, "08:00")) {
		t.Fatalf("Fri 19:00 -> %v starts=%v ok=%v, want start Mon 08:00", next, starts, ok)
	}
	if got := describeNextChange(at(8, "08:00"), true, at(7, "19:00")); got != "The stack starts tomorrow at 08:00" {
		t.Errorf("describe = %q", got)
	}
	if got := describeNextChange(at(14, "08:00"), true, at(11, "19:00")); got != "The stack starts Mon at 08:00" {
		t.Errorf("describe = %q", got)
	}
}

func TestValidateSchedule(t *testing.T) {
	ok := config.StackSchedule{Enabled: true, Days: []string{"mon"}, Start: "08:00", Stop: "18:00"}
	if err := validateSchedule(ok); err != nil {
		t.Fatalf("valid schedule rejected: %v", err)
	}
	bad := []config.StackSchedule{
		{Enabled: true, Days: nil, Start: "08:00", Stop: "18:00"},
		{Enabled: true, Days: []string{"mon"}, Start: "08:00", Stop: "08:00"},
		{Enabled: true, Days: []string{"mon"}, Start: "25:00", Stop: "18:00"},
		{Enabled: true, Days: []string{"maandag"}, Start: "08:00", Stop: "18:00"},
	}
	for _, s := range bad {
		if validateSchedule(s) == nil {
			t.Errorf("invalid schedule accepted: %+v", s)
		}
	}
	// A switched-off schedule may have no days ticked yet.
	if err := validateSchedule(config.StackSchedule{Start: "08:00", Stop: "18:00", Days: []string{}}); err != nil {
		t.Errorf("disabled schedule without days rejected: %v", err)
	}
}

func TestScheduleDefaults(t *testing.T) {
	s := withScheduleDefaults(config.StackSchedule{})
	if len(s.Days) != 5 || s.Days[0] != "mon" || s.Days[4] != "fri" || s.Start != "08:00" || s.Stop != "18:00" {
		t.Fatalf("defaults = %+v", s)
	}
	// Explicitly no days stays no days.
	if s := withScheduleDefaults(config.StackSchedule{Days: []string{}}); len(s.Days) != 0 {
		t.Fatalf("empty day list replaced: %+v", s.Days)
	}
}
