//go:build windows

package core

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"goampp/internal/config"
)

// Pure MySQL-backup logic: when is a backup due, where does it go, which old
// backups may be removed. backup.go runs the dumps.

const (
	backupDaily          = "daily"
	backupWeekly         = "weekly"
	defaultBackupTime    = "22:00"
	defaultBackupWeekday = "sun"
	backupRunLayout      = "2006-01-02_150405"
	backupAllFile        = "all-databases.sql.gz"
	backupUsersFile      = "users.sql.gz"
	defaultBackupMaxAge  = 90 // days
)

// backupRunDirRe matches the folders this feature creates, and only those:
// retention never touches anything else in the backup folder.
var backupRunDirRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}_\d{6}$`)

func withBackupDefaults(b config.MySQLBackup) config.MySQLBackup {
	if b.Frequency != backupWeekly {
		b.Frequency = backupDaily
	}
	if !slices.Contains(ScheduleDayKeys, b.Weekday) {
		b.Weekday = defaultBackupWeekday
	}
	if b.Time == "" {
		b.Time = defaultBackupTime
	}
	if b.Keep < 0 {
		b.Keep = 0
	}
	if b.MaxAgeDays == 0 || b.MaxAgeDays < -1 {
		b.MaxAgeDays = defaultBackupMaxAge
	}
	return b
}

func validateBackup(b config.MySQLBackup) error {
	if _, err := parseClock(b.Time); err != nil {
		return err
	}
	if b.Frequency != backupDaily && b.Frequency != backupWeekly {
		return fmt.Errorf("unknown frequency %q", b.Frequency)
	}
	if b.Frequency == backupWeekly && !slices.Contains(ScheduleDayKeys, b.Weekday) {
		return fmt.Errorf("unknown day %q", b.Weekday)
	}
	return nil
}

// backupFolder is the folder backups are written to.
func backupFolder(b config.MySQLBackup, baseDir string) string {
	if b.Folder != "" {
		return b.Folder
	}
	return filepath.Join(baseDir, "backups", "mysql")
}

// isBackupSlot reports whether day d is a backup day.
func isBackupDay(b config.MySQLBackup, d time.Time) bool {
	return b.Frequency != backupWeekly || dayKey(d.Weekday()) == b.Weekday
}

func slotOn(b config.MySQLBackup, d time.Time) time.Time {
	mins, _ := parseClock(b.Time)
	y, m, day := d.Date()
	return time.Date(y, m, day, mins/60, mins%60, 0, 0, d.Location())
}

// lastBackupSlot is the most recent scheduled backup moment at or before now.
func lastBackupSlot(b config.MySQLBackup, now time.Time) time.Time {
	for i := 0; i <= 7; i++ {
		d := now.AddDate(0, 0, -i)
		if s := slotOn(b, d); isBackupDay(b, d) && !s.After(now) {
			return s
		}
	}
	return time.Time{}
}

// nextBackupSlot is the first scheduled backup moment after now.
func nextBackupSlot(b config.MySQLBackup, now time.Time) time.Time {
	for i := 0; i <= 7; i++ {
		d := now.AddDate(0, 0, i)
		if s := slotOn(b, d); isBackupDay(b, d) && s.After(now) {
			return s
		}
	}
	return time.Time{}
}

// backupDue reports whether a scheduled backup has not run yet: the latest
// slot lies after the last attempt. A slot missed while the PC was off is
// therefore caught up on the next start, once.
func backupDue(b config.MySQLBackup, now time.Time) bool {
	if !b.Enabled || validateBackup(b) != nil {
		return false
	}
	last, err := time.Parse(time.RFC3339, b.LastRun)
	if err != nil {
		return false // no baseline yet: SetMySQLBackup sets one when enabling
	}
	slot := lastBackupSlot(b, now)
	return !slot.IsZero() && slot.After(last)
}

// backupsToRemove returns the run folders to delete: those beyond the newest
// keep (0 = no limit) and those older than maxAgeDays (-1 = no limit), by the
// date in their name. The newest backup is never removed, and only folders
// named like a backup run that hold the full dump are considered.
func backupsToRemove(folder string, keep, maxAgeDays int, now time.Time) []string {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	type run struct {
		name string
		at   time.Time
	}
	var runs []run
	for _, e := range entries {
		if !e.IsDir() || !backupRunDirRe.MatchString(e.Name()) {
			continue
		}
		at, err := time.ParseInLocation(backupRunLayout, e.Name(), now.Location())
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(folder, e.Name(), backupAllFile)); err != nil {
			continue
		}
		runs = append(runs, run{e.Name(), at})
	}
	slices.SortFunc(runs, func(a, b run) int { return b.at.Compare(a.at) }) // newest first

	cutoff := time.Time{}
	if maxAgeDays > 0 {
		cutoff = now.AddDate(0, 0, -maxAgeDays)
	}
	var out []string
	for i, r := range runs {
		if i == 0 {
			continue // always keep the newest backup
		}
		tooMany := keep > 0 && i >= keep
		tooOld := !cutoff.IsZero() && r.at.Before(cutoff)
		if tooMany || tooOld {
			out = append(out, filepath.Join(folder, r.name))
		}
	}
	return out
}

// describeBackupSlot renders "today at 22:00" style text.
func describeBackupSlot(at, now time.Time) string {
	day := at.Format("Mon 2 Jan")
	switch {
	case sameDay(at, now):
		day = "today"
	case sameDay(at, now.AddDate(0, 0, 1)):
		day = "tomorrow"
	}
	return day + " at " + at.Format("15:04")
}
