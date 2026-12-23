//go:build windows

package gui

import (
	"errors"
	"fmt"
	"os"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"goampp/internal/core"
	"goampp/internal/instance"
)

// The "Without signing in" card: shows the Task Scheduler task that runs
// Xhin GoAmpp in the background and lets you create, replace or remove it.

var taskUI struct {
	status *widget.Label
	create *widget.Button
	remove *widget.Button
	tasks  []instance.TaskInfo
}

const defaultTaskName = "Xhin GoAmpp (background)"

func buildTaskControls() fyne.CanvasObject {
	taskUI.status = widget.NewLabel("Startup task: checking…")
	taskUI.status.Wrapping = fyne.TextWrapWord
	taskUI.create = widget.NewButtonWithIcon("Create startup task…", theme.ContentAddIcon(), showCreateTaskDialog)
	taskUI.remove = widget.NewButtonWithIcon("Remove", theme.DeleteIcon(), confirmRemoveTask)
	taskUI.remove.Hide()
	refreshTaskStatus()
	return container.NewVBox(taskUI.status, container.NewHBox(taskUI.create, taskUI.remove))
}

func refreshTaskStatus() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	go func() {
		tasks, err := instance.FindBackgroundTasks(exe)
		fyne.Do(func() {
			taskUI.tasks = tasks
			switch {
			case err != nil:
				taskUI.status.SetText("Startup task: " + err.Error())
			case len(tasks) == 0:
				taskUI.status.SetText("Startup task: none yet. Create one to run Xhin GoAmpp from Windows startup, without signing in.")
				taskUI.create.SetText("Create startup task…")
				taskUI.remove.Hide()
			default:
				t := tasks[0]
				text := fmt.Sprintf("Startup task: %s — runs as %s, %s", t.Full(), t.User, stateText(t.State))
				if t.Highest {
					text += ", with highest privileges"
				}
				if t.Args != "--background" {
					text += fmt.Sprintf(" (arguments %q, expected --background)", t.Args)
				}
				if len(tasks) > 1 {
					text += fmt.Sprintf(". %d more task(s) also start Xhin GoAmpp; only one is needed", len(tasks)-1)
				}
				taskUI.status.SetText(text + ".")
				taskUI.create.SetText("Replace…")
				taskUI.remove.Show()
			}
		})
	}()
}

func stateText(s string) string {
	switch s {
	case "Ready":
		return "ready"
	case "Running":
		return "running"
	case "Disabled":
		return "DISABLED"
	}
	return s
}

func showCreateTaskDialog() {
	exe, err := os.Executable()
	if err != nil {
		dialog.ShowError(err, core.App.Win)
		return
	}
	folder := widget.NewEntry()
	folder.SetPlaceHolder(`\  (top level)  or  Portal_2027`)
	name := widget.NewEntry()
	name.SetText(defaultTaskName)
	user := widget.NewEntry()
	user.SetText(instance.CurrentUser())
	highest := widget.NewCheck("Run with highest privileges (recommended)", nil)
	highest.SetChecked(true)

	var replace *instance.TaskInfo
	if len(taskUI.tasks) > 0 {
		t := taskUI.tasks[0]
		replace = &t
		folder.SetText(t.Path)
		name.SetText(t.Name)
		if t.User != "" {
			user.SetText(t.User)
		}
		highest.SetChecked(t.Highest)
	}

	form := widget.NewForm(
		widget.NewFormItem("Task folder", folder),
		widget.NewFormItem("Task name", name),
		widget.NewFormItem("Account", user),
	)
	info := wrapMuted("The task starts " + exe + " --background at Windows startup, whether anyone is signed in or not. " +
		"Windows first asks for administrator confirmation (UAC), then for the account's password in its own window; " +
		"Xhin GoAmpp never sees the password. The task is started at once: while this window is open it only waits, " +
		"and it takes over when you quit or sign out.")
	content := container.NewVBox(form, highest, info)

	d := dialog.NewCustomConfirm("Startup task (without signing in)", "Create", "Cancel", content, func(ok bool) {
		if !ok {
			return
		}
		opts := instance.TaskOptions{Folder: folder.Text, Name: name.Text, User: user.Text, Highest: highest.Checked, Replace: replace}
		taskUI.create.Disable()
		taskUI.status.SetText("Startup task: waiting for administrator confirmation and the password…")
		go func() {
			account, err := instance.CreateBackgroundTask(opts, exe)
			fyne.Do(func() {
				taskUI.create.Enable()
				switch {
				case errors.Is(err, instance.ErrUACDeclined), errors.Is(err, instance.ErrCancelled):
					core.App.AppendLog("startup task: " + err.Error())
				case err != nil:
					core.App.AppendLog("startup task: " + err.Error())
					dialog.ShowError(fmt.Errorf("the startup task was not created: %w", err), core.App.Win)
				default:
					core.App.AppendLog(fmt.Sprintf("startup task %s%s created (runs as %s)", instance.NormalizeFolder(opts.Folder), opts.Name, account))
					dialog.ShowInformation("Startup task", "The task is created and runs as "+account+
						". From now on Xhin GoAmpp starts with Windows, without signing in. It waits while this window is open.", core.App.Win)
				}
				refreshTaskStatus()
			})
		}()
	}, core.App.Win)
	d.Resize(fyne.NewSize(620, 0))
	d.Show()
}

func confirmRemoveTask() {
	if len(taskUI.tasks) == 0 {
		return
	}
	t := taskUI.tasks[0]
	exe, _ := os.Executable()
	dialog.ShowConfirm("Remove startup task",
		"Remove "+t.Full()+"? Xhin GoAmpp then no longer starts without signing in. A copy running in the background keeps running until Windows restarts. "+
			"Windows asks for administrator confirmation (UAC).",
		func(ok bool) {
			if !ok {
				return
			}
			go func() {
				err := instance.RemoveBackgroundTask(t, exe)
				fyne.Do(func() {
					if err != nil && !errors.Is(err, instance.ErrUACDeclined) {
						dialog.ShowError(err, core.App.Win)
					}
					if err == nil {
						core.App.AppendLog("startup task " + t.Full() + " removed")
					}
					refreshTaskStatus()
				})
			}()
		}, core.App.Win)
}
