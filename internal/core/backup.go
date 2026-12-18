//go:build windows

package core

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"goampp/internal/config"
	"goampp/internal/packages"
)

// MySQL backups: mariadb-dump of every database into all-databases.sql.gz,
// plus the accounts and grants as CREATE USER / GRANT statements in
// users.sql.gz, in one dated folder per run. When MySQL is stopped at backup
// time it is started for the dump and stopped again afterwards.

var (
	backupMu      sync.Mutex // one backup at a time
	backupCfgMu   sync.Mutex // guards App.Cfg.Settings.MySQLBackup
	backupOnce    sync.Once
	backupRunning atomic.Bool
	backupNotify  = make(chan struct{}, 1)
	errBackupBusy = errors.New("a backup is already running")
)

// MySQLBackupSettings returns the saved backup settings with defaults.
func MySQLBackupSettings() config.MySQLBackup {
	backupCfgMu.Lock()
	defer backupCfgMu.Unlock()
	return withBackupDefaults(App.Cfg.Settings.MySQLBackup)
}

// SetMySQLBackup validates and saves the settings the Backup page edits. The
// last-run bookkeeping is kept; switching backups on starts counting from
// now, so it does not fire a backup for a slot that passed before.
func SetMySQLBackup(b config.MySQLBackup) error {
	b = withBackupDefaults(b)
	if err := validateBackup(b); err != nil {
		return err
	}
	backupCfgMu.Lock()
	before := App.Cfg.Settings.MySQLBackup
	b.LastRun, b.LastResult = before.LastRun, before.LastResult
	if b.Enabled && (!before.Enabled || b.LastRun == "") {
		b.LastRun = time.Now().Format(time.RFC3339)
	}
	App.Cfg.Settings.MySQLBackup = b
	err := config.SaveConfig(App.BaseDir, App.Cfg)
	if err != nil {
		App.Cfg.Settings.MySQLBackup = before
	}
	backupCfgMu.Unlock()
	return err
}

func recordBackupResult(attempt time.Time, result string) {
	backupCfgMu.Lock()
	App.Cfg.Settings.MySQLBackup.LastRun = attempt.Format(time.RFC3339)
	App.Cfg.Settings.MySQLBackup.LastResult = result
	if err := config.SaveConfig(App.BaseDir, App.Cfg); err != nil {
		App.AppendLog("[backup] saving status: " + err.Error())
	}
	backupCfgMu.Unlock()
	select {
	case backupNotify <- struct{}{}:
	default:
	}
}

// MySQLBackupChanged delivers a signal after each backup, for the page.
func MySQLBackupChanged() <-chan struct{} { return backupNotify }

// MySQLBackupRunning reports whether a backup is in progress.
func MySQLBackupRunning() bool { return backupRunning.Load() }

// MySQLBackupStatus describes the last and next backup for the page.
func MySQLBackupStatus(b config.MySQLBackup, now time.Time) string {
	var parts []string
	if backupRunning.Load() {
		parts = append(parts, "Backup in progress…")
	} else if b.LastResult != "" {
		parts = append(parts, b.LastResult)
	} else {
		parts = append(parts, "No backup made yet.")
	}
	if b.Enabled {
		if next := nextBackupSlot(b, now); !next.IsZero() {
			parts = append(parts, "Next backup: "+describeBackupSlot(next, now)+".")
		}
	} else {
		parts = append(parts, "Automatic backups are off.")
	}
	return strings.Join(parts, " ")
}

// MySQLBackupFolder is where backups are written.
func MySQLBackupFolder() string {
	return backupFolder(MySQLBackupSettings(), App.BaseDir)
}

// BackupMySQLNow runs a backup straight away. Run it off the UI goroutine.
func BackupMySQLNow() {
	if err := runMySQLBackup(time.Now(), "manual"); err != nil && !errors.Is(err, errBackupBusy) {
		App.AppendLog("[backup] " + err.Error())
	}
}

// StartMySQLBackupScheduler starts the scheduler once.
func StartMySQLBackupScheduler() {
	backupOnce.Do(func() { go runMySQLBackupScheduler() })
}

func runMySQLBackupScheduler() {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		now := time.Now()
		if b := MySQLBackupSettings(); backupDue(b, now) {
			_ = runMySQLBackup(now, "scheduled")
		}
		<-tick.C
	}
}

func runMySQLBackup(now time.Time, kind string) error {
	if !backupMu.TryLock() {
		return errBackupBusy
	}
	defer backupMu.Unlock()
	backupRunning.Store(true)
	defer backupRunning.Store(false)
	recordBackupNotifyOnly()

	b := MySQLBackupSettings()
	dir, err := dumpMySQL(b, now)
	if err != nil {
		result := fmt.Sprintf("Last backup FAILED on %s: %v", now.Format("Mon 2 Jan 15:04"), err)
		App.AppendLog("[backup] " + kind + " backup failed: " + err.Error())
		recordBackupResult(now, result)
		Notify("backup_failed", "MySQL backup FAILED",
			fmt.Sprintf("The %s MySQL backup of %s failed:\n\n  %v\n\nCheck the Backup page in Xhin GoAmpp.", kind, now.Format("Mon 2 Jan 2006 15:04"), err))
		return err
	}
	App.AppendLog(fmt.Sprintf("[backup] %s backup written to %s", kind, dir))
	for _, old := range backupsToRemove(filepath.Dir(dir), b.Keep, b.MaxAgeDays, now) {
		if err := os.RemoveAll(old); err != nil {
			App.AppendLog("[backup] removing old backup " + old + ": " + err.Error())
		} else {
			App.AppendLog("[backup] removed old backup " + filepath.Base(old))
		}
	}
	recordBackupResult(now, fmt.Sprintf("Last backup OK on %s.", now.Format("Mon 2 Jan 15:04")))
	Notify("backup_ok", "MySQL backup OK",
		fmt.Sprintf("The %s MySQL backup of %s succeeded.\n\nSaved in: %s", kind, now.Format("Mon 2 Jan 2006 15:04"), dir))
	return nil
}

func recordBackupNotifyOnly() {
	select {
	case backupNotify <- struct{}{}:
	default:
	}
}

// dumpMySQL writes one backup run and returns its folder.
func dumpMySQL(b config.MySQLBackup, now time.Time) (string, error) {
	ms := App.findService("MySQL")
	if ms == nil || ms.Service == nil || !packages.IsInstalled("MySQL", App.BaseDir) {
		return "", errors.New("MySQL is not installed")
	}
	binDir := filepath.Join(App.BaseDir, "bin", "mysql", "bin")
	exe := ""
	for _, name := range []string{"mariadb-dump.exe", "mysqldump.exe"} {
		if _, err := os.Stat(filepath.Join(binDir, name)); err == nil {
			exe = filepath.Join(binDir, name)
			break
		}
	}
	if exe == "" {
		return "", errors.New("mariadb-dump.exe not found in " + binDir)
	}
	port := ms.Conf.Port
	if port == 0 {
		port = 3306
	}

	if !ms.Service.Running() {
		App.AppendLog("[backup] MySQL is stopped — starting it for the backup")
		if err := ms.Service.Start(); err != nil {
			return "", fmt.Errorf("starting MySQL: %w", err)
		}
		defer func() {
			App.AppendLog("[backup] stopping MySQL again")
			_ = ms.Service.Stop()
			UiRefreshServices()
		}()
		UiRefreshServices()
	}
	if err := waitForPort(port, 60*time.Second); err != nil {
		return "", err
	}

	dir := filepath.Join(backupFolder(b, App.BaseDir), now.Format(backupRunLayout))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	conn := []string{"--host=127.0.0.1", "--port=" + strconv.Itoa(port), "--user=root", "--default-character-set=utf8mb4"}
	var env []string
	if b.Password != "" {
		env = append(env, "MYSQL_PWD="+b.Password)
	}

	all := append(append([]string{}, conn...),
		"--all-databases", "--single-transaction", "--routines", "--events", "--triggers",
		"--hex-blob", "--flush-privileges")
	if msg, err := runDumpGz(exe, all, env, filepath.Join(dir, backupAllFile)); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("%v %s", err, msg)
	}

	// Accounts and grants as portable statements; --insert-ignore writes
	// CREATE USER IF NOT EXISTS, so restoring twice is safe. --system=users needs
	// MariaDB 10.5+; when it is missing the full dump above still holds the
	// mysql database, so only log it.
	users := append(append([]string{}, conn...),
		"--system=users", "--insert-ignore", "--no-data", "--no-create-info", "--no-create-db", "--skip-triggers", "--databases", "mysql")
	if msg, err := runDumpGz(exe, users, env, filepath.Join(dir, backupUsersFile)); err != nil {
		App.AppendLog(fmt.Sprintf("[backup] users dump skipped: %v %s", err, msg))
	}
	_ = os.WriteFile(filepath.Join(dir, "README.txt"), []byte(backupReadme), 0o644)
	return dir, nil
}

const backupReadme = "Xhin GoAmpp MySQL backup\r\n" +
	"\r\n" +
	"all-databases.sql.gz  every database, including the mysql system database\r\n" +
	"users.sql.gz          user accounts and grants as CREATE USER / GRANT\r\n" +
	"\r\n" +
	"Restore (in a terminal opened from the MySQL row, after unpacking with 7-Zip):\r\n" +
	"  mariadb -u root < all-databases.sql\r\n" +
	"or only the users:\r\n" +
	"  mariadb -u root < users.sql\r\n"

// runDumpGz runs a dump command and gzips its output into path. A partial
// file never stays behind.
func runDumpGz(exe string, args, env []string, path string) (string, error) {
	tmp := path + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	gz := gzip.NewWriter(f)
	var stderr bytes.Buffer
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = gz
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	runErr := cmd.Run()
	gzErr := gz.Close()
	fErr := f.Close()
	if err := errors.Join(runErr, gzErr, fErr); err != nil {
		_ = os.Remove(tmp)
		return strings.TrimSpace(stderr.String()), err
	}
	return "", os.Rename(tmp, path)
}

func waitForPort(port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for {
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			_ = c.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("MySQL did not answer on port %d", port)
		}
		time.Sleep(time.Second)
	}
}
