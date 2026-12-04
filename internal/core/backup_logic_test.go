//go:build windows

package core

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"goampp/internal/config"
)

func TestBackupSlotsDaily(t *testing.T) {
	b := withBackupDefaults(config.MySQLBackup{Enabled: true}) // daily 22:00
	if got := lastBackupSlot(b, at(7, "21:59")); !got.Equal(at(6, "22:00")) {
		t.Errorf("last slot before 22:00 = %v, want yesterday 22:00", got)
	}
	if got := lastBackupSlot(b, at(7, "22:00")); !got.Equal(at(7, "22:00")) {
		t.Errorf("last slot at 22:00 = %v, want today 22:00", got)
	}
	if got := nextBackupSlot(b, at(7, "22:00")); !got.Equal(at(8, "22:00")) {
		t.Errorf("next slot at 22:00 = %v, want tomorrow 22:00", got)
	}
}

func TestBackupSlotsWeekly(t *testing.T) {
	b := withBackupDefaults(config.MySQLBackup{Enabled: true, Frequency: "weekly", Weekday: "wed", Time: "23:30"})
	// Monday 7 Dec -> next is Wednesday 9 Dec; last was Wednesday 2 Dec.
	if got := nextBackupSlot(b, at(7, "12:00")); !got.Equal(at(9, "23:30")) {
		t.Errorf("next weekly slot = %v, want Wed 9 Dec 23:30", got)
	}
	if got := lastBackupSlot(b, at(7, "12:00")); !got.Equal(at(2, "23:30")) {
		t.Errorf("last weekly slot = %v, want Wed 2 Dec 23:30", got)
	}
}

func TestBackupDue(t *testing.T) {
	b := withBackupDefaults(config.MySQLBackup{Enabled: true})
	b.LastRun = at(7, "09:00").Format(time.RFC3339) // enabled Monday morning

	if backupDue(b, at(7, "21:59")) {
		t.Error("due before the first slot")
	}
	if !backupDue(b, at(7, "22:00")) {
		t.Error("not due at the slot")
	}
	b.LastRun = at(7, "22:00").Format(time.RFC3339)
	if backupDue(b, at(7, "23:00")) {
		t.Error("due again after it ran")
	}
	// PC off from Monday night until Thursday morning: one catch-up.
	if !backupDue(b, at(10, "08:00")) {
		t.Error("missed backup not caught up")
	}
	b.LastRun = at(10, "08:00").Format(time.RFC3339)
	if backupDue(b, at(10, "09:00")) {
		t.Error("catch-up repeated")
	}

	off := b
	off.Enabled = false
	if backupDue(off, at(10, "22:00")) {
		t.Error("due while switched off")
	}
	noBaseline := withBackupDefaults(config.MySQLBackup{Enabled: true})
	if backupDue(noBaseline, at(10, "22:00")) {
		t.Error("due without a baseline")
	}
}

func TestBackupFolderDefault(t *testing.T) {
	if got := backupFolder(config.MySQLBackup{}, `C:\xhingoampp`); got != filepath.Join(`C:\xhingoampp`, "backups", "mysql") {
		t.Errorf("default folder = %q", got)
	}
	if got := backupFolder(config.MySQLBackup{Folder: `D:\Backups`}, `C:\xhingoampp`); got != `D:\Backups` {
		t.Errorf("chosen folder = %q", got)
	}
}

func makeBackupRuns(t *testing.T, dir string, runs ...string) {
	t.Helper()
	for _, r := range runs {
		if err := os.MkdirAll(filepath.Join(dir, r), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, r, backupAllFile), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupsToRemoveByCount(t *testing.T) {
	dir := t.TempDir()
	runs := []string{"2026-12-01_220000", "2026-12-02_220000", "2026-12-03_220000", "2026-12-04_220000"}
	makeBackupRuns(t, dir, runs...)
	// Things retention must never touch.
	_ = os.MkdirAll(filepath.Join(dir, "my-own-folder"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "2026-11-01_220000"), 0o755) // no dump inside
	_ = os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)

	now := at(4, "22:01")
	got := backupsToRemove(dir, 2, -1, now)
	want := []string{filepath.Join(dir, runs[1]), filepath.Join(dir, runs[0])}
	if !slices.Equal(got, want) {
		t.Fatalf("remove = %v, want %v", got, want)
	}
	if got := backupsToRemove(dir, 0, -1, now); got != nil {
		t.Fatalf("keep all removed %v", got)
	}
	if got := backupsToRemove(dir, 10, -1, now); got != nil {
		t.Fatalf("keep 10 removed %v", got)
	}
}

func TestBackupsToRemoveByAge(t *testing.T) {
	dir := t.TempDir()
	makeBackupRuns(t, dir, "2026-08-01_220000", "2026-09-05_220000", "2026-09-06_220000", "2026-12-04_220000")
	now := at(5, "10:00") // 5 Dec 2026; 90 days back is 6 Sep 10:00

	got := backupsToRemove(dir, 0, 90, now)
	want := []string{filepath.Join(dir, "2026-09-05_220000"), filepath.Join(dir, "2026-08-01_220000")}
	if !slices.Equal(got, want) {
		t.Fatalf("remove = %v, want %v", got, want)
	}
	if got := backupsToRemove(dir, 0, -1, now); got != nil {
		t.Fatalf("no age limit removed %v", got)
	}
	// Count and age together remove the union of both: keep 3 alone would
	// remove only 1 Aug, the age limit adds 5 Sep.
	got = backupsToRemove(dir, 3, 90, now)
	want = []string{filepath.Join(dir, "2026-09-05_220000"), filepath.Join(dir, "2026-08-01_220000")}
	if !slices.Equal(got, want) {
		t.Fatalf("count+age remove = %v, want %v", got, want)
	}
	// Keep 1 removes everything but the newest, whatever its age.
	if got := backupsToRemove(dir, 1, 90, now); len(got) != 3 {
		t.Fatalf("keep 1 removed %v, want 3 folders", got)
	}
}

// After a long pause the only backups left are all old: the newest stays.
func TestBackupsToRemoveKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	makeBackupRuns(t, dir, "2026-01-01_220000", "2026-01-02_220000")
	got := backupsToRemove(dir, 0, 30, at(5, "10:00"))
	if want := []string{filepath.Join(dir, "2026-01-01_220000")}; !slices.Equal(got, want) {
		t.Fatalf("remove = %v, want %v", got, want)
	}
}

func TestBackupMaxAgeDefault(t *testing.T) {
	if got := withBackupDefaults(config.MySQLBackup{}).MaxAgeDays; got != 90 {
		t.Fatalf("default max age = %d, want 90", got)
	}
	if got := withBackupDefaults(config.MySQLBackup{MaxAgeDays: -1}).MaxAgeDays; got != -1 {
		t.Fatalf("never = %d, want -1", got)
	}
}

func TestValidateBackup(t *testing.T) {
	if err := validateBackup(withBackupDefaults(config.MySQLBackup{})); err != nil {
		t.Fatalf("defaults rejected: %v", err)
	}
	if validateBackup(config.MySQLBackup{Frequency: "daily", Time: "24:00"}) == nil {
		t.Error("bad time accepted")
	}
	if validateBackup(config.MySQLBackup{Frequency: "hourly", Time: "22:00"}) == nil {
		t.Error("bad frequency accepted")
	}
}
