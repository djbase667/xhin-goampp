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

func TestBackupsToRemove(t *testing.T) {
	dir := t.TempDir()
	runs := []string{"2026-12-01_220000", "2026-12-02_220000", "2026-12-03_220000", "2026-12-04_220000"}
	for _, r := range runs {
		if err := os.MkdirAll(filepath.Join(dir, r), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, r, backupAllFile), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Things retention must never touch.
	_ = os.MkdirAll(filepath.Join(dir, "my-own-folder"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "2026-11-01_220000"), 0o755) // no dump inside
	_ = os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)

	got := backupsToRemove(dir, 2)
	want := []string{filepath.Join(dir, runs[1]), filepath.Join(dir, runs[0])}
	if !slices.Equal(got, want) {
		t.Fatalf("remove = %v, want %v", got, want)
	}
	if got := backupsToRemove(dir, 0); got != nil {
		t.Fatalf("keep all removed %v", got)
	}
	if got := backupsToRemove(dir, 10); got != nil {
		t.Fatalf("keep 10 removed %v", got)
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
