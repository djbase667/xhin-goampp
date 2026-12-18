//go:build windows

package core

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"goampp/internal/config"
	"goampp/internal/packages"
)

// The stack scheduler starts the web stack when its window opens and stops
// it when the window closes. It acts only on those changes, so a service
// started by hand outside the window keeps running until the next stop time,
// and switching the schedule on outside the window stops nothing. It works
// while Xhin GoAmpp runs, including minimised to the tray.

var (
	scheduleMu    sync.Mutex
	scheduleOnce  sync.Once
	scheduleReset = make(chan struct{}, 1)
)

// StackScheduleSettings returns the saved schedule with defaults filled in.
func StackScheduleSettings() config.StackSchedule {
	scheduleMu.Lock()
	defer scheduleMu.Unlock()
	s := App.Cfg.Settings.Schedule
	s.Days = slices.Clone(s.Days)
	return withScheduleDefaults(s)
}

// SetStackSchedule validates and saves the schedule, then makes the
// scheduler look at it again right away.
func SetStackSchedule(s config.StackSchedule) error {
	if err := validateSchedule(s); err != nil {
		return err
	}
	scheduleMu.Lock()
	before := App.Cfg.Settings.Schedule
	App.Cfg.Settings.Schedule = s
	err := config.SaveConfig(App.BaseDir, App.Cfg)
	if err != nil {
		App.Cfg.Settings.Schedule = before
	}
	scheduleMu.Unlock()
	if err != nil {
		return err
	}
	select {
	case scheduleReset <- struct{}{}:
	default:
	}
	return nil
}

// StackScheduleServices lists the services the schedule starts and stops.
func StackScheduleServices(s config.StackSchedule) []string {
	var out []string
	for _, name := range essentialServicesActive() {
		if name == "MySQL" && s.MySQLSeparate {
			continue
		}
		out = append(out, name)
	}
	return out
}

// StackScheduleStatus describes what the schedule does next, for the page.
func StackScheduleStatus(s config.StackSchedule, now time.Time) string {
	if !s.Enabled {
		return "The schedule is off."
	}
	if err := validateSchedule(s); err != nil {
		return "Not active: " + err.Error() + "."
	}
	at, starts, ok := nextScheduleChange(s, now)
	if !ok {
		return "No start time in the coming week."
	}
	state := "outside its hours"
	if scheduleActive(s, now) {
		state = "within its hours"
	}
	return fmt.Sprintf("Now %s. %s.", state, describeNextChange(at, starts, now))
}

// StartStackScheduler starts the scheduler once. AutoStartServices calls it
// when the front end is up.
func StartStackScheduler() {
	scheduleOnce.Do(func() { go runStackScheduler() })
}

func runStackScheduler() {
	// -1 means "not known yet": the first look may start the stack but
	// never stops it, so opening the app or saving the schedule outside
	// the window leaves running services alone.
	last := -1
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		s := StackScheduleSettings()
		if !s.Enabled || validateSchedule(s) != nil {
			last = -1
		} else {
			state := 0
			if scheduleActive(s, time.Now()) {
				state = 1
			}
			if state != last {
				switch {
				case state == 1:
					scheduledStart(s)
				case last == 1:
					scheduledStop(s)
				}
				last = state
			}
		}
		select {
		case <-tick.C:
		case <-scheduleReset:
			last = -1
		}
	}
}

func scheduledStart(s config.StackSchedule) {
	names := StackScheduleServices(s)
	App.AppendLog(fmt.Sprintf("[schedule] %s–%s: starting %s", s.Start, s.Stop, strings.Join(names, ", ")))
	Notify("schedule", "Schedule started the web stack",
		fmt.Sprintf("The schedule (%s–%s) started: %s.", s.Start, s.Stop, strings.Join(names, ", ")))
	for _, name := range names {
		ms := App.findService(name)
		if ms == nil || ms.Service == nil || !ms.Conf.Enabled || ms.Service.Running() {
			continue
		}
		if _, ok := packages.DownloadCatalog[name]; ok && !packages.IsInstalled(name, App.BaseDir) {
			App.AppendLog(fmt.Sprintf("[schedule] %s is not installed — skipped", name))
			continue
		}
		StartService(ms)
		time.Sleep(400 * time.Millisecond)
	}
	UiRefreshServices()
}

func scheduledStop(s config.StackSchedule) {
	names := StackScheduleServices(s)
	App.AppendLog(fmt.Sprintf("[schedule] %s: stopping %s", s.Stop, strings.Join(names, ", ")))
	Notify("schedule", "Schedule stopped the web stack",
		fmt.Sprintf("The schedule stopped at %s: %s.", s.Stop, strings.Join(names, ", ")))
	for _, name := range slices.Backward(names) {
		if name == "MySQL" && MySQLBackupRunning() {
			App.AppendLog("[schedule] MySQL is busy with a backup — left running")
			continue
		}
		if ms := App.findService(name); ms != nil && ms.Service != nil && ms.Service.Running() {
			if err := ms.Service.Stop(); err != nil {
				App.AppendLog(fmt.Sprintf("[schedule] %s: stop: %v", name, err))
			}
		}
	}
	UiRefreshServices()
}
