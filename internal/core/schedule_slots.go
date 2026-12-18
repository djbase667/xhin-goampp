//go:build windows

package core

import "time"

// slotSpec is a daily or weekly moment, shared by the MySQL backup and the
// automatic update check.
type slotSpec struct {
	frequency string // "daily" or "weekly"
	weekday   string // "mon" ... "sun", for weekly
	clock     string // "22:00"
}

func (s slotSpec) isDay(d time.Time) bool {
	return s.frequency != "weekly" || dayKey(d.Weekday()) == s.weekday
}

func (s slotSpec) on(d time.Time) time.Time {
	mins, _ := parseClock(s.clock)
	y, m, day := d.Date()
	return time.Date(y, m, day, mins/60, mins%60, 0, 0, d.Location())
}

// last is the most recent slot at or before now.
func (s slotSpec) last(now time.Time) time.Time {
	for i := 0; i <= 7; i++ {
		d := now.AddDate(0, 0, -i)
		if t := s.on(d); s.isDay(d) && !t.After(now) {
			return t
		}
	}
	return time.Time{}
}

// next is the first slot after now.
func (s slotSpec) next(now time.Time) time.Time {
	for i := 0; i <= 7; i++ {
		d := now.AddDate(0, 0, i)
		if t := s.on(d); s.isDay(d) && t.After(now) {
			return t
		}
	}
	return time.Time{}
}

// due reports whether a slot passed after lastRun (RFC 3339). A slot missed
// while the PC was off is therefore caught up once, on the next start.
func (s slotSpec) due(lastRun string, now time.Time) bool {
	last, err := time.Parse(time.RFC3339, lastRun)
	if err != nil {
		return false
	}
	slot := s.last(now)
	return !slot.IsZero() && slot.After(last)
}
