//go:build windows

package gui

import (
	"fmt"
	"os"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"goampp/internal/core"
)

var configBackupUI struct {
	list *fyne.Container
}

// buildConfigBackupCard is the "Config files" card on the Backup page.
func buildConfigBackupCard() fyne.CanvasObject {
	configBackupUI.list = container.NewVBox()
	open := widget.NewButtonWithIcon("Open folder", theme.FolderOpenIcon(), func() {
		dir := core.ConfigBackupFolder()
		_ = os.MkdirAll(dir, 0o755)
		core.OpenFolder(dir)
	})
	updates := widget.NewButtonWithIcon("Update backups", theme.HistoryIcon(), func() {
		dir := core.UpdateBackupFolder()
		_ = os.MkdirAll(dir, 0o755)
		core.OpenFolder(dir)
	})
	refreshConfigBackupList()
	return newTitledCard("Config files",
		"Back up the configuration files of an installed package on demand. When a backup already exists you choose to overwrite it or keep both. Private keys of the local HTTPS certificate are never copied. Package updates keep your configuration and save it, with the new version's clean defaults, under Update backups.",
		container.NewHBox(updates, open), configBackupUI.list)
}

func refreshConfigBackupList() {
	if configBackupUI.list == nil {
		return
	}
	configBackupUI.list.Objects = nil
	for _, info := range core.ConfigBackupPackages() {
		info := info
		detail := fmt.Sprintf("%d file(s) · no backup yet", info.Files)
		if info.HasLast {
			detail = fmt.Sprintf("%d file(s) · last backup %s", info.Files, info.Last.Format("Mon 2 Jan 2006 15:04"))
		}
		btn := widget.NewButtonWithIcon("Back up", theme.DocumentSaveIcon(), func() { askConfigBackup(info.Name) })
		row := container.NewBorder(nil, nil,
			container.NewHBox(container.NewCenter(serviceAvatar(info.Name, 20)), hSpace(4),
				container.NewCenter(boldText(info.Name, 12.5)), hSpace(8),
				container.NewCenter(mutedText(detail, 11.5))),
			btn)
		configBackupUI.list.Add(row)
	}
	if len(configBackupUI.list.Objects) == 0 {
		configBackupUI.list.Add(mutedText("No installed packages with configuration files yet.", 12))
	}
	configBackupUI.list.Refresh()
}

// askConfigBackup backs up a package's configuration files, first asking
// whether to overwrite the previous backup when there is one.
func askConfigBackup(name string) {
	info, ok := core.ConfigBackupInfoFor(name)
	if !ok {
		dialog.ShowInformation("Config backup", name+" has no configuration files to back up.", core.App.Win)
		return
	}
	if !info.HasLast {
		runConfigBackup(name, false)
		return
	}
	msg := widget.NewLabel(fmt.Sprintf(
		"%s already has a configuration backup from %s.\n\nOverwrite it with the current files, or keep it and add a new backup?",
		name, info.Last.Format("Mon 2 Jan 2006 15:04")))
	msg.Wrapping = fyne.TextWrapWord
	d := dialog.NewCustomWithoutButtons("Back up "+name+" config", msg, core.App.Win)
	overwrite := widget.NewButtonWithIcon("Overwrite previous", theme.ViewRefreshIcon(), func() {
		d.Hide()
		runConfigBackup(name, true)
	})
	overwrite.Importance = widget.WarningImportance
	keep := widget.NewButtonWithIcon("Keep both", theme.ContentAddIcon(), func() {
		d.Hide()
		runConfigBackup(name, false)
	})
	keep.Importance = widget.HighImportance
	cancel := widget.NewButton("Cancel", func() { d.Hide() })
	d.SetButtons([]fyne.CanvasObject{cancel, overwrite, keep})
	d.Resize(fyne.NewSize(460, 0))
	d.Show()
}

func runConfigBackup(name string, overwrite bool) {
	go func() {
		dir, err := core.BackupConfigFiles(name, overwrite)
		fyne.Do(func() {
			refreshConfigBackupList()
			if err != nil {
				dialog.ShowError(err, core.App.Win)
				return
			}
			core.SetStatus(fmt.Sprintf("%s config backed up to %s", name, dir))
		})
	}()
}
