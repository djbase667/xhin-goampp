//go:build windows

package core

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"goampp/internal/config"
	"goampp/internal/packages"
)

// The automatic update check: on a schedule (weekly on Thursday at 22:00
// unless changed) it looks for new versions of every installed package and
// of Xhin GoAmpp itself, shows them on the Services and Updates pages and,
// when e-mail notifications are on, mails the list. It only checks; nothing
// is installed without the user.

const (
	defaultScanFrequency = "weekly"
	defaultScanWeekday   = "thu"
	defaultScanTime      = "22:00"
)

var (
	scanCfgMu  sync.Mutex
	scanOnce   sync.Once
	scanBusy   atomic.Bool
	scanNotify = make(chan struct{}, 1)
)

// UpdateCheckEnabled reports whether the automatic check is on (default).
func UpdateCheckEnabled(u config.UpdateCheck) bool { return u.Enabled == nil || *u.Enabled }

func withUpdateCheckDefaults(u config.UpdateCheck) config.UpdateCheck {
	if u.Frequency != "daily" && u.Frequency != "weekly" {
		u.Frequency = defaultScanFrequency
	}
	if !slices.Contains(ScheduleDayKeys, u.Weekday) {
		u.Weekday = defaultScanWeekday
	}
	if _, err := parseClock(u.Time); err != nil {
		u.Time = defaultScanTime
	}
	return u
}

func scanSlots(u config.UpdateCheck) slotSpec {
	return slotSpec{frequency: u.Frequency, weekday: u.Weekday, clock: u.Time}
}

// UpdateCheckSettings returns the saved settings with defaults.
func UpdateCheckSettings() config.UpdateCheck {
	scanCfgMu.Lock()
	defer scanCfgMu.Unlock()
	return withUpdateCheckDefaults(App.Cfg.Settings.UpdateCheck)
}

// SetUpdateCheck saves the schedule the Updates page edits, keeping the
// bookkeeping of the last run.
func SetUpdateCheck(enabled bool, frequency, weekday, clock string) error {
	if _, err := parseClock(clock); err != nil {
		return err
	}
	scanCfgMu.Lock()
	defer scanCfgMu.Unlock()
	before := App.Cfg.Settings.UpdateCheck
	u := before
	u.Enabled = &enabled
	u.Frequency, u.Weekday, u.Time = frequency, weekday, clock
	u = withUpdateCheckDefaults(u)
	if enabled && (!UpdateCheckEnabled(before) || u.LastRun == "") {
		u.LastRun = time.Now().Format(time.RFC3339)
	}
	App.Cfg.Settings.UpdateCheck = u
	if err := config.SaveConfig(App.BaseDir, App.Cfg); err != nil {
		App.Cfg.Settings.UpdateCheck = before
		return err
	}
	return nil
}

// UpdateCheckStatus describes the last and next check for the page.
func UpdateCheckStatus(u config.UpdateCheck, now time.Time) string {
	var parts []string
	switch {
	case scanBusy.Load():
		parts = append(parts, "Checking for updates…")
	case u.LastResult != "":
		parts = append(parts, u.LastResult)
	default:
		parts = append(parts, "No automatic check has run yet.")
	}
	if UpdateCheckEnabled(u) {
		if next := scanSlots(u).next(now); !next.IsZero() {
			parts = append(parts, "Next check: "+describeBackupSlot(next, now)+".")
		}
	} else {
		parts = append(parts, "Automatic checks are off.")
	}
	return strings.Join(parts, " ")
}

// UpdateCheckChanged signals after every check, for the page.
func UpdateCheckChanged() <-chan struct{} { return scanNotify }

// UpdateCheckRunning reports whether a check is in progress.
func UpdateCheckRunning() bool { return scanBusy.Load() }

// StartUpdateCheckScheduler starts the scheduler once.
func StartUpdateCheckScheduler() {
	scanOnce.Do(func() { go runUpdateCheckScheduler() })
}

func runUpdateCheckScheduler() {
	// First start after this feature arrived: count from now, so it does
	// not check (and mail) the moment the app opens.
	scanCfgMu.Lock()
	if App.Cfg.Settings.UpdateCheck.LastRun == "" {
		App.Cfg.Settings.UpdateCheck.LastRun = time.Now().Format(time.RFC3339)
		_ = config.SaveConfig(App.BaseDir, App.Cfg)
	}
	scanCfgMu.Unlock()

	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		u := UpdateCheckSettings()
		if UpdateCheckEnabled(u) && scanSlots(u).due(u.LastRun, time.Now()) {
			RunUpdateCheck(true)
		}
		<-tick.C
	}
}

func signalUpdateCheck() {
	select {
	case scanNotify <- struct{}{}:
	default:
	}
}

// RunUpdateCheck checks the packages and Xhin GoAmpp now. scheduled marks a
// run by the scheduler; only those send the e-mail notification.
func RunUpdateCheck(scheduled bool) {
	if !scanBusy.CompareAndSwap(false, true) {
		return
	}
	defer scanBusy.Store(false)
	signalUpdateCheck()
	defer signalUpdateCheck()
	started := time.Now()
	App.AppendLog("[update check] looking for new versions")

	// Wait for a package install or update in progress to finish.
	for i := 0; i < 60; i++ {
		if packages.UpdateOperationMu.TryLock() {
			packages.UpdateOperationMu.Unlock()
			break
		}
		time.Sleep(10 * time.Second)
	}
	RefreshAllServiceUpdates()
	uiUpdateCheckDone()
	pkgs := AvailableServiceUpdates()

	rel, appNewer, appErr := CheckAppUpdate()
	if appErr != nil {
		App.AppendLog("[update check] Xhin GoAmpp: " + appErr.Error())
	}

	var lines []string
	if appNewer {
		lines = append(lines, fmt.Sprintf("Xhin GoAmpp: %s → %s (Updates page → Update now)", Version, rel.Tag))
	}
	for _, p := range pkgs {
		lines = append(lines, fmt.Sprintf("%s: %s → %s",
			p.Name, CompactServiceVersion(p.Name, p.Current.Version), CompactServiceVersion(p.Name, p.Latest.Version)))
	}

	stamp := started.Format("Mon 2 Jan 15:04")
	result := fmt.Sprintf("Last check %s: everything is up to date.", stamp)
	if len(lines) > 0 {
		result = fmt.Sprintf("Last check %s: %d update(s) available.", stamp, len(lines))
	}
	if appErr != nil && len(lines) == 0 {
		result = fmt.Sprintf("Last check %s: packages up to date; Xhin GoAmpp itself could not be checked.", stamp)
	}
	App.AppendLog("[update check] " + result)

	scanCfgMu.Lock()
	App.Cfg.Settings.UpdateCheck.LastRun = started.Format(time.RFC3339)
	App.Cfg.Settings.UpdateCheck.LastResult = result
	if err := config.SaveConfig(App.BaseDir, App.Cfg); err != nil {
		App.AppendLog("[update check] saving status: " + err.Error())
	}
	scanCfgMu.Unlock()

	if scheduled && len(lines) > 0 {
		subject := fmt.Sprintf("%d update(s) available", len(lines))
		body := "New versions are available:\n\n  " + strings.Join(lines, "\n  ") +
			"\n\nPackages are updated from the Services page (Update all); Xhin GoAmpp itself from the Updates page." +
			"\nYour configuration is kept during package updates."
		Notify("updates", subject, body)
	}
}
