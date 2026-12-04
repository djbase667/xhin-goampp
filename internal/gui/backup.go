//go:build windows

package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"goampp/internal/config"
	"goampp/internal/core"
)

var backupUI struct {
	enabled   *widget.Check
	status    *widget.Label
	now       *widget.Button
	frequency *widget.RadioGroup
	weekday   *widget.Select
	clock     *widget.Select
	folder    *widget.Label
	keep      *widget.Select
	maxAge    *widget.Select
	password  *widget.Entry

	folderValue string // "" = default folder
	loading     bool
}

var (
	backupDayNames   = []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}
	backupKeepLabels = []string{"All backups", "Last 7", "Last 14", "Last 30", "Last 60"}
	backupKeepValues = []int{0, 7, 14, 30, 60}
	backupAgeLabels  = []string{"Never", "30 days", "60 days", "90 days", "180 days", "365 days"}
	backupAgeValues  = []int{-1, 30, 60, 90, 180, 365}
)

func buildBackupPage() (fyne.CanvasObject, fyne.CanvasObject) {
	save := func() { saveBackup() }

	backupUI.enabled = widget.NewCheck("Back up all MySQL databases automatically", func(bool) { save() })
	backupUI.status = widget.NewLabel("")
	backupUI.status.TextStyle = fyne.TextStyle{Bold: true}
	backupUI.status.Wrapping = fyne.TextWrapWord
	backupUI.now = widget.NewButtonWithIcon("Back up now", theme.DownloadIcon(), func() {
		backupUI.now.Disable()
		go func() {
			core.BackupMySQLNow()
			fyne.Do(refreshBackupStatus)
		}()
	})
	openBtn := widget.NewButtonWithIcon("Open folder", theme.FolderOpenIcon(), func() {
		dir := core.MySQLBackupFolder()
		_ = os.MkdirAll(dir, 0o755)
		core.OpenFolder(dir)
	})

	backupUI.frequency = widget.NewRadioGroup([]string{"Daily", "Weekly"}, func(string) { save() })
	backupUI.frequency.Horizontal = true
	backupUI.weekday = widget.NewSelect(backupDayNames, func(string) { save() })
	backupUI.clock = widget.NewSelect(clockOptions(""), func(string) { save() })
	when := container.NewHBox(
		backupUI.frequency, hSpace(12),
		container.NewCenter(widget.NewLabel("on")), minSized(backupUI.weekday, 130, 0), hSpace(12),
		container.NewCenter(widget.NewLabel("at")), minSized(backupUI.clock, 110, 0),
	)

	backupUI.folder = widget.NewLabel("")
	backupUI.folder.Wrapping = fyne.TextWrapBreak
	choose := widget.NewButtonWithIcon("Choose…", theme.FolderIcon(), func() {
		dialog.ShowFolderOpen(func(uri fyne.ListableURI, err error) {
			if err != nil || uri == nil {
				return
			}
			backupUI.folderValue = filepath.FromSlash(uri.Path())
			save()
		}, core.App.Win)
	})
	reset := widget.NewButton("Use default", func() {
		backupUI.folderValue = ""
		save()
	})

	backupUI.keep = widget.NewSelect(backupKeepLabels, func(string) { save() })
	backupUI.maxAge = widget.NewSelect(backupAgeLabels, func(string) { save() })

	backupUI.password = widget.NewPasswordEntry()
	backupUI.password.SetPlaceHolder("No password")
	backupUI.password.OnSubmitted = func(string) { save() }
	setPw := widget.NewButton("Save", save)

	mainCard := newTitledCard("MySQL backup",
		"Dumps every database into all-databases.sql.gz and the user accounts with their grants into users.sql.gz, in one dated folder per backup. If MySQL is stopped at backup time it is started for the dump and stopped again. A backup missed while the PC was off runs the next time Xhin GoAmpp starts.",
		nil, container.NewVBox(backupUI.enabled, backupUI.status, container.NewHBox(backupUI.now, openBtn)))
	whenCard := newTitledCard("When", "Works while Xhin GoAmpp is running, also minimised to the tray.", nil, when)
	whereCard := newTitledCard("Where", "", nil,
		container.NewBorder(nil, nil, nil, container.NewHBox(choose, reset), backupUI.folder))
	keepCard := newTitledCard("Keep",
		"After each successful backup, older backups are deleted when they exceed the number to keep or the age limit. The newest backup is always kept.",
		nil, container.NewHBox(
			container.NewCenter(widget.NewLabel("Keep")), minSized(backupUI.keep, 150, 0), hSpace(16),
			container.NewCenter(widget.NewLabel("Delete backups older than")), minSized(backupUI.maxAge, 130, 0),
		))
	pwCard := newTitledCard("MySQL root password",
		"Only needed if you gave MySQL's root user a password. It is stored in config.json.",
		nil, container.NewBorder(nil, nil, nil, setPw, backupUI.password))

	go func() {
		for range core.MySQLBackupChanged() {
			fyne.Do(refreshBackupStatus)
		}
	}()

	refreshBackupPage()
	return nil, container.NewVScroll(container.NewVBox(
		mainCard, vSpace(8), whenCard, vSpace(8), whereCard, vSpace(8), keepCard, vSpace(8), pwCard,
		vSpace(16), buildConfigBackupCard()))
}

func refreshBackupPage() {
	if backupUI.enabled == nil {
		return
	}
	b := core.MySQLBackupSettings()
	backupUI.loading = true
	backupUI.enabled.SetChecked(b.Enabled)
	if b.Frequency == "weekly" {
		backupUI.frequency.SetSelected("Weekly")
	} else {
		backupUI.frequency.SetSelected("Daily")
	}
	backupUI.weekday.SetSelected(backupDayNames[slices.Index(core.ScheduleDayKeys, b.Weekday)])
	backupUI.clock.Options = clockOptions(b.Time)
	backupUI.clock.SetSelected(b.Time)
	backupUI.folderValue = b.Folder
	keepIdx := slices.Index(backupKeepValues, b.Keep)
	if keepIdx < 0 {
		backupUI.keep.Options = append(slices.Clone(backupKeepLabels), "Last "+strconv.Itoa(b.Keep))
		backupUI.keep.SetSelected("Last " + strconv.Itoa(b.Keep))
	} else {
		backupUI.keep.Options = backupKeepLabels
		backupUI.keep.SetSelected(backupKeepLabels[keepIdx])
	}
	ageLabel := fmt.Sprintf("%d days", b.MaxAgeDays)
	if i := slices.Index(backupAgeValues, b.MaxAgeDays); i >= 0 {
		ageLabel = backupAgeLabels[i]
		backupUI.maxAge.Options = backupAgeLabels
	} else {
		backupUI.maxAge.Options = append(slices.Clone(backupAgeLabels), ageLabel)
	}
	backupUI.maxAge.SetSelected(ageLabel)
	backupUI.password.SetText(b.Password)
	backupUI.loading = false
	refreshBackupStatus()
	refreshConfigBackupList()
}

func refreshBackupStatus() {
	if backupUI.status == nil {
		return
	}
	b := core.MySQLBackupSettings()
	backupUI.status.SetText(core.MySQLBackupStatus(b, time.Now()))
	backupUI.folder.SetText(core.MySQLBackupFolder())
	if backupUI.frequency.Selected == "Weekly" {
		backupUI.weekday.Enable()
	} else {
		backupUI.weekday.Disable()
	}
	if core.MySQLBackupRunning() {
		backupUI.now.Disable()
	} else {
		backupUI.now.Enable()
	}
}

func backupFromUI() config.MySQLBackup {
	b := config.MySQLBackup{
		Enabled:   backupUI.enabled.Checked,
		Frequency: strings.ToLower(backupUI.frequency.Selected),
		Time:      backupUI.clock.Selected,
		Folder:    backupUI.folderValue,
		Password:  backupUI.password.Text,
	}
	if i := slices.Index(backupDayNames, backupUI.weekday.Selected); i >= 0 {
		b.Weekday = core.ScheduleDayKeys[i]
	}
	if i := slices.Index(backupKeepLabels, backupUI.keep.Selected); i >= 0 {
		b.Keep = backupKeepValues[i]
	} else if n, err := strconv.Atoi(strings.TrimPrefix(backupUI.keep.Selected, "Last ")); err == nil {
		b.Keep = n
	}
	if i := slices.Index(backupAgeLabels, backupUI.maxAge.Selected); i >= 0 {
		b.MaxAgeDays = backupAgeValues[i]
	} else if n, err := strconv.Atoi(strings.TrimSuffix(backupUI.maxAge.Selected, " days")); err == nil {
		b.MaxAgeDays = n
	}
	return b
}

func saveBackup() {
	if backupUI.loading || backupUI.enabled == nil {
		return
	}
	if err := core.SetMySQLBackup(backupFromUI()); err != nil {
		backupUI.status.SetText(fmt.Sprintf("Not saved: %v.", err))
		return
	}
	refreshBackupStatus()
}
