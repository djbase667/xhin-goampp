//go:build windows

package gui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"goampp/internal/config"
	"goampp/internal/core"
)

var scheduleUI struct {
	enabled  *widget.Check
	days     []*widget.Check
	start    *widget.Select
	stop     *widget.Select
	mysql    *widget.Check
	services *canvas.Text
	status   *widget.Label
	loading  bool
}

var scheduleDayLabels = []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}

func buildSchedulePage() (fyne.CanvasObject, fyne.CanvasObject) {
	save := func(bool) { saveSchedule() }

	scheduleUI.enabled = widget.NewCheck("Start and stop the web stack automatically", save)
	scheduleUI.status = widget.NewLabel("")
	scheduleUI.status.TextStyle = fyne.TextStyle{Bold: true}
	scheduleUI.status.Wrapping = fyne.TextWrapWord

	dayRow := container.NewHBox()
	scheduleUI.days = nil
	for _, label := range scheduleDayLabels {
		c := widget.NewCheck(label, save)
		scheduleUI.days = append(scheduleUI.days, c)
		dayRow.Add(c)
	}

	scheduleUI.start = widget.NewSelect(clockOptions(""), func(string) { saveSchedule() })
	scheduleUI.stop = widget.NewSelect(clockOptions(""), func(string) { saveSchedule() })
	times := container.NewHBox(
		container.NewCenter(widget.NewLabel("Start")), minSized(scheduleUI.start, 110, 0),
		hSpace(16),
		container.NewCenter(widget.NewLabel("Stop")), minSized(scheduleUI.stop, 110, 0),
	)

	scheduleUI.mysql = widget.NewCheck("Keep MySQL running separately — the schedule never starts or stops it", save)
	scheduleUI.services = mutedText("", 12)

	mainCard := newTitledCard("Schedule",
		"Works while Xhin GoAmpp is running, also minimised to the tray. Starting a service by hand outside these hours is allowed; the next stop time stops it again.",
		nil, container.NewVBox(scheduleUI.enabled, scheduleUI.status))
	whenCard := newTitledCard("When",
		"The stack runs on the ticked days from the start time until the stop time. A stop time earlier than the start time runs past midnight.",
		nil, container.NewVBox(dayRow, times))
	stackCard := newTitledCard("Stack", "", nil, container.NewVBox(scheduleUI.mysql, scheduleUI.services))

	refreshSchedulePage()
	return nil, container.NewVScroll(container.NewVBox(mainCard, vSpace(8), whenCard, vSpace(8), stackCard))
}

// clockOptions lists times in 15-minute steps, plus extra when a saved time
// (edited by hand in config.json) falls between them.
func clockOptions(extra string) []string {
	var out []string
	for m := 0; m < 24*60; m += 15 {
		out = append(out, fmt.Sprintf("%02d:%02d", m/60, m%60))
	}
	if extra != "" && !slices.Contains(out, extra) {
		out = append(out, extra)
		slices.Sort(out)
	}
	return out
}

func refreshSchedulePage() {
	if scheduleUI.enabled == nil {
		return
	}
	s := core.StackScheduleSettings()
	scheduleUI.loading = true
	scheduleUI.enabled.SetChecked(s.Enabled)
	for i, c := range scheduleUI.days {
		c.SetChecked(slices.Contains(s.Days, core.ScheduleDayKeys[i]))
	}
	scheduleUI.start.Options = clockOptions(s.Start)
	scheduleUI.start.SetSelected(s.Start)
	scheduleUI.stop.Options = clockOptions(s.Stop)
	scheduleUI.stop.SetSelected(s.Stop)
	scheduleUI.mysql.SetChecked(s.MySQLSeparate)
	scheduleUI.loading = false
	showScheduleState(s, "")
}

func scheduleFromUI() config.StackSchedule {
	s := config.StackSchedule{
		Enabled:       scheduleUI.enabled.Checked,
		Days:          []string{},
		Start:         scheduleUI.start.Selected,
		Stop:          scheduleUI.stop.Selected,
		MySQLSeparate: scheduleUI.mysql.Checked,
	}
	for i, c := range scheduleUI.days {
		if c.Checked {
			s.Days = append(s.Days, core.ScheduleDayKeys[i])
		}
	}
	return s
}

func saveSchedule() {
	if scheduleUI.loading || scheduleUI.enabled == nil {
		return
	}
	s := scheduleFromUI()
	if err := core.SetStackSchedule(s); err != nil {
		showScheduleState(s, "Not saved: "+err.Error()+".")
		return
	}
	showScheduleState(s, "")
}

func showScheduleState(s config.StackSchedule, problem string) {
	text := problem
	if text == "" {
		text = core.StackScheduleStatus(s, time.Now())
	}
	scheduleUI.status.SetText(text)
	scheduleUI.services.Text = "Started and stopped together: " + strings.Join(core.StackScheduleServices(s), ", ")
	scheduleUI.services.Refresh()
}
