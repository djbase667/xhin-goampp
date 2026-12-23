//go:build windows

package gui

import (
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"goampp/internal/core"
)

var startupUI struct {
	windows *widget.Check
	list    *fyne.Container
}

func buildStartupPage() (fyne.CanvasObject, fyne.CanvasObject) {
	startupUI.windows = widget.NewCheck("Launch Xhin GoAmpp when I sign in to Windows (starts minimised to the tray)", func(v bool) {
		if v == core.IsAutoStartEnabled() {
			return
		}
		core.ToggleAutoStart()
	})
	winCard := newTitledCard("Windows", "", nil, startupUI.windows)

	openLog := widget.NewButtonWithIcon("Open log file", theme.DocumentIcon(), func() {
		if p := core.LogFilePath(); p != "" {
			core.OpenPath(p)
		}
	})
	bgCard := newTitledCard("Without signing in (servers)",
		"Xhin GoAmpp can run without a window, for example from a Task Scheduler task \"At system startup\" with \"Run whether user is logged on or not\" and the action C:\\xhingoampp\\xhingoampp.exe --background. "+
			"It then starts the ticked services and runs the schedule, backups, update check and e-mails. Opening the window asks to take over; quitting the window starts the task again. "+
			"Without a desktop the background mode is chosen automatically. Everything is logged to logs\\xhingoampp.log.",
		nil, container.NewHBox(openLog))

	startupUI.list = container.NewGridWrap(fyne.NewSize(300, 56))
	svcCard := newTitledCard("Services started by Xhin GoAmpp",
		"Ticked services start every time Xhin GoAmpp opens. Only installed services are listed.",
		nil, container.NewVScroll(startupUI.list))

	refreshStartupPage()
	return nil, container.NewBorder(container.NewVBox(winCard, vSpace(8), bgCard, vSpace(8)), nil, nil, nil, svcCard)
}

func refreshStartupPage() {
	if startupUI.list == nil {
		return
	}
	startupUI.windows.SetChecked(core.IsAutoStartEnabled())

	startupUI.list.Objects = nil
	for _, ms := range core.App.Services {
		if !core.StartupServiceEligible(ms) {
			continue
		}
		name := ms.Conf.Name
		label := name
		if ms.Conf.Port > 0 {
			label += fmt.Sprintf("  :%d", ms.Conf.Port)
		}
		check := widget.NewCheck(label, nil)
		check.SetChecked(core.AutoStartContains(name))
		check.OnChanged = func(v bool) {
			if err := core.SetServiceAutoStart(name, v); err != nil {
				core.App.AppendLog("startup services: " + err.Error())
				return
			}
			state := "skip"
			if v {
				state = "start"
			}
			core.App.AppendLog(fmt.Sprintf("startup services: %s → %s", name, state))
		}
		startupUI.list.Add(newCard(container.NewBorder(nil, nil, serviceAvatar(name, 24), nil, check)))
	}
	if len(startupUI.list.Objects) == 0 {
		startupUI.list.Add(mutedText("No installed services yet — install some from Services.", 13))
	}
	startupUI.list.Refresh()
}
