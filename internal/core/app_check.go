//go:build windows

package core

import (
	"fmt"
	"sync"
	"time"

	"goampp/internal/config"
)

// Daily check for a new Xhin GoAmpp, separate from the weekly package
// check. It runs once a day (counted from the last check, so also after a
// restart), shows the result on the Updates page and mails each new
// version once.

var appWatchOnce sync.Once

// AppDailyCheckEnabled reports whether the daily check is on (default).
func AppDailyCheckEnabled(u config.UpdateCheck) bool { return u.AppDaily == nil || *u.AppDaily }

// SetAppDailyCheck switches the daily check on or off.
func SetAppDailyCheck(on bool) error {
	scanCfgMu.Lock()
	defer scanCfgMu.Unlock()
	before := App.Cfg.Settings.UpdateCheck.AppDaily
	App.Cfg.Settings.UpdateCheck.AppDaily = &on
	if err := config.SaveConfig(App.BaseDir, App.Cfg); err != nil {
		App.Cfg.Settings.UpdateCheck.AppDaily = before
		return err
	}
	return nil
}

// appCheckDue reports whether a day passed since the last daily check.
func appCheckDue(last string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339, last)
	return err != nil || now.Sub(t) >= 24*time.Hour
}

// StartAppUpdateWatcher starts the daily check once.
func StartAppUpdateWatcher() {
	appWatchOnce.Do(func() {
		go func() {
			time.Sleep(2 * time.Minute) // let the start settle
			for {
				u := UpdateCheckSettings()
				if AppDailyCheckEnabled(u) && appCheckDue(u.AppLastCheck, time.Now()) {
					runAppDailyCheck()
				}
				time.Sleep(10 * time.Minute)
			}
		}()
	})
}

func runAppDailyCheck() {
	rel, newer, err := CheckAppUpdate()
	now := time.Now()
	scanCfgMu.Lock()
	App.Cfg.Settings.UpdateCheck.AppLastCheck = now.Format(time.RFC3339)
	announce := err == nil && newer && App.Cfg.Settings.UpdateCheck.AppNotified != rel.Tag
	if announce {
		App.Cfg.Settings.UpdateCheck.AppNotified = rel.Tag
	}
	if serr := config.SaveConfig(App.BaseDir, App.Cfg); serr != nil {
		App.AppendLog("[app check] saving: " + serr.Error())
	}
	scanCfgMu.Unlock()
	signalUpdateCheck()

	switch {
	case err != nil:
		App.AppendLog("[app check] " + err.Error())
	case newer:
		App.AppendLog(fmt.Sprintf("[app check] Xhin GoAmpp %s is available (installed %s)", rel.Tag, Version))
	default:
		App.AppendLog("[app check] Xhin GoAmpp is up to date (" + Version + ")")
	}
	if announce {
		Notify("app_update", "Xhin GoAmpp "+rel.Tag+" is available",
			fmt.Sprintf("A new version of Xhin GoAmpp is available: %s (installed: %s).\n\n"+
				"Install it from the Updates page (Update now). The services are stopped for a moment and Xhin GoAmpp restarts.\n\n"+
				"Release notes: %s", rel.Tag, Version, rel.Page))
	}
}
