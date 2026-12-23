//go:build windows

package gui

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"goampp/internal/core"
)

var updUI struct {
	appState *widget.Label
	check    *widget.Button
	update   *widget.Button
	notes    *widget.Hyperlink
	appDaily *widget.Check

	enabled *widget.Check
	freq    *widget.RadioGroup
	weekday *widget.Select
	clock   *widget.Select
	status  *widget.Label
	scanNow *widget.Button

	loading   bool
	checkedUI bool
}

func buildUpdatesPage() (fyne.CanvasObject, fyne.CanvasObject) {
	// Xhin GoAmpp itself
	updUI.appState = widget.NewLabel("")
	updUI.appState.Wrapping = fyne.TextWrapWord
	updUI.check = widget.NewButtonWithIcon("Check now", theme.ViewRefreshIcon(), func() { checkAppUpdateAsync() })
	updUI.update = widget.NewButtonWithIcon("Update now…", theme.DownloadIcon(), confirmAppUpdate)
	updUI.update.Importance = widget.HighImportance
	updUI.update.Disable()
	page, _ := url.Parse(core.AppReleasesPage())
	updUI.notes = widget.NewHyperlink("Release notes", page)
	updUI.appDaily = widget.NewCheck("Check every day for a new Xhin GoAmpp (and e-mail it once)", func(on bool) {
		if updUI.loading {
			return
		}
		if err := core.SetAppDailyCheck(on); err != nil {
			updUI.appState.SetText("Not saved: " + err.Error())
		}
	})
	appCard := newTitledCard("Xhin GoAmpp",
		"Updating downloads the new version from GitHub, checks it, stops the running services, replaces Xhin GoAmpp and restarts it. Your settings and data stay.",
		nil, container.NewVBox(updUI.appState, container.NewHBox(updUI.check, updUI.update, updUI.notes), updUI.appDaily))

	// Automatic check
	save := func() { saveUpdateCheck() }
	updUI.enabled = widget.NewCheck("Check for new versions automatically", func(bool) { save() })
	updUI.freq = widget.NewRadioGroup([]string{"Daily", "Weekly"}, func(string) { save() })
	updUI.freq.Horizontal = true
	updUI.weekday = widget.NewSelect(backupDayNames, func(string) { save() })
	updUI.clock = widget.NewSelect(clockOptions(""), func(string) { save() })
	updUI.status = widget.NewLabel("")
	updUI.status.TextStyle = fyne.TextStyle{Bold: true}
	updUI.status.Wrapping = fyne.TextWrapWord
	updUI.scanNow = widget.NewButtonWithIcon("Check everything now", theme.SearchIcon(), func() {
		updUI.scanNow.Disable()
		go core.RunUpdateCheck(false)
	})
	when := container.NewHBox(
		updUI.freq, hSpace(12),
		container.NewCenter(widget.NewLabel("on")), minSized(updUI.weekday, 130, 0), hSpace(12),
		container.NewCenter(widget.NewLabel("at")), minSized(updUI.clock, 110, 0),
	)
	scanCard := newTitledCard("Automatic update check",
		"Looks for new versions of the installed packages and of Xhin GoAmpp. It only checks: nothing is installed without you. To get an e-mail when something is found, set up the Notifications page.",
		nil, container.NewVBox(updUI.enabled, when, updUI.status, container.NewHBox(updUI.scanNow)))

	go func() {
		for range core.UpdateCheckChanged() {
			fyne.Do(func() {
				refreshUpdateCheckStatus()
				refreshAppUpdateState()
			})
		}
	}()

	refreshUpdatesPage()
	return nil, container.NewVScroll(container.NewVBox(appCard, vSpace(8), scanCard))
}

func refreshUpdatesPage() {
	if updUI.enabled == nil {
		return
	}
	u := core.UpdateCheckSettings()
	updUI.loading = true
	updUI.appDaily.SetChecked(core.AppDailyCheckEnabled(u))
	updUI.enabled.SetChecked(core.UpdateCheckEnabled(u))
	if u.Frequency == "daily" {
		updUI.freq.SetSelected("Daily")
	} else {
		updUI.freq.SetSelected("Weekly")
	}
	if i := slices.Index(core.ScheduleDayKeys, u.Weekday); i >= 0 {
		updUI.weekday.SetSelected(backupDayNames[i])
	}
	updUI.clock.Options = clockOptions(u.Time)
	updUI.clock.SetSelected(u.Time)
	updUI.loading = false
	refreshUpdateCheckStatus()
	refreshAppUpdateState()
	if !updUI.checkedUI {
		updUI.checkedUI = true
		if _, _, checked, _ := core.LastAppUpdateCheck(); checked.IsZero() {
			checkAppUpdateAsync()
		}
	}
}

func refreshUpdateCheckStatus() {
	if updUI.status == nil {
		return
	}
	updUI.status.SetText(core.UpdateCheckStatus(core.UpdateCheckSettings(), time.Now()))
	if updUI.freq.Selected == "Weekly" {
		updUI.weekday.Enable()
	} else {
		updUI.weekday.Disable()
	}
	if core.UpdateCheckRunning() {
		updUI.scanNow.Disable()
	} else {
		updUI.scanNow.Enable()
	}
}

func refreshAppUpdateState() {
	if updUI.appState == nil {
		return
	}
	rel, newer, checked, err := core.LastAppUpdateCheck()
	lines := []string{"Installed: " + core.Version}
	switch {
	case checked.IsZero():
		lines = append(lines, "Not checked yet.")
	case err != nil:
		lines = append(lines, "Could not check: "+err.Error())
	case newer:
		lines = append(lines, fmt.Sprintf("New version available: %s (released %s).", rel.Tag, rel.Published.Local().Format("2 Jan 2006")))
	case core.Version == "dev":
		lines = append(lines, fmt.Sprintf("Latest release: %s. This is a development build, which is not updated automatically.", rel.Tag))
	default:
		lines = append(lines, fmt.Sprintf("Up to date (latest release %s).", rel.Tag))
	}
	if !checked.IsZero() {
		lines = append(lines, "Checked "+checked.Format("Mon 2 Jan 15:04")+".")
	}
	updUI.appState.SetText(strings.Join(lines, "\n"))
	if newer && err == nil {
		updUI.update.Enable()
	} else {
		updUI.update.Disable()
	}
	if rel.Page != "" {
		if u, perr := url.Parse(rel.Page); perr == nil {
			updUI.notes.SetURL(u)
		}
	}
}

func checkAppUpdateAsync() {
	if updUI.check != nil {
		updUI.check.Disable()
	}
	go func() {
		_, _, _ = core.CheckAppUpdate()
		fyne.Do(func() {
			refreshAppUpdateState()
			if updUI.check != nil {
				updUI.check.Enable()
			}
		})
	}()
}

func confirmAppUpdate() {
	rel, newer, _, err := core.LastAppUpdateCheck()
	if err != nil || !newer {
		return
	}
	running, _ := core.RunningServiceCount()
	msg := fmt.Sprintf("Update Xhin GoAmpp from %s to %s?\n\n", core.Version, rel.Tag)
	if running > 0 {
		msg += fmt.Sprintf("The %d running service(s) are stopped first. ", running)
	}
	if core.AppUpdateUsesSetup(rel) {
		msg += "Windows then asks for administrator confirmation (UAC), so the setup can also update the version in the list of installed programs. "
	}
	msg += "Xhin GoAmpp then restarts by itself; services set to start with Xhin GoAmpp start again."
	dialog.ShowConfirm("Update Xhin GoAmpp", msg, func(ok bool) {
		if !ok {
			return
		}
		updUI.update.Disable()
		updUI.check.Disable()
		updUI.appState.SetText(fmt.Sprintf("Downloading and installing %s…", rel.Tag))
		go func() {
			if err := core.ApplyAppUpdate(rel); err != nil {
				core.App.AppendLog("[self-update] " + err.Error())
				fyne.Do(func() {
					refreshAppUpdateState()
					updUI.check.Enable()
					dialog.ShowError(fmt.Errorf("the update was not installed: %w", err), core.App.Win)
				})
			}
		}()
	}, core.App.Win)
}

func saveUpdateCheck() {
	if updUI.loading || updUI.enabled == nil {
		return
	}
	freq := strings.ToLower(updUI.freq.Selected)
	day := "thu"
	if i := slices.Index(backupDayNames, updUI.weekday.Selected); i >= 0 {
		day = core.ScheduleDayKeys[i]
	}
	if err := core.SetUpdateCheck(updUI.enabled.Checked, freq, day, updUI.clock.Selected); err != nil {
		updUI.status.SetText("Not saved: " + err.Error() + ".")
		return
	}
	refreshUpdateCheckStatus()
}
