//go:build windows

package gui

import (
	"fmt"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"goampp/internal/config"
	"goampp/internal/core"
)

var (
	mailSecurityLabels = []string{"STARTTLS (port 587)", "SSL/TLS (port 465)", "None (port 25)"}
	mailSecurityKeys   = []string{"starttls", "tls", "none"}
	mailSecurityPorts  = []string{"587", "465", "25"}
)

var notifyUI struct {
	enabled    *widget.Check
	host       *widget.Entry
	security   *widget.Select
	port       *widget.Entry
	skipVerify *widget.Check
	username   *widget.Entry
	password   *widget.Entry
	from       *widget.Entry
	to         *widget.Entry
	status     *widget.Label
	save, test *widget.Button
	check      *widget.Button

	events     *fyne.Container
	eventsNote *widget.Label

	pwTouched bool
	loading   bool
}

func buildNotificationsPage() (fyne.CanvasObject, fyne.CanvasObject) {
	notifyUI.enabled = widget.NewCheck("Send notifications by e-mail", nil)
	notifyUI.host = widget.NewEntry()
	notifyUI.host.SetPlaceHolder("smtp.example.com")
	notifyUI.port = widget.NewEntry()
	notifyUI.security = widget.NewSelect(mailSecurityLabels, func(label string) {
		if notifyUI.loading {
			return
		}
		// Follow the standard port unless the user typed another one.
		if p := strings.TrimSpace(notifyUI.port.Text); p == "" || indexOf(mailSecurityPorts, p) >= 0 {
			notifyUI.port.SetText(mailSecurityPorts[indexOf(mailSecurityLabels, label)])
		}
	})
	notifyUI.skipVerify = widget.NewCheck("Accept a self-signed server certificate", nil)
	notifyUI.username = widget.NewEntry()
	notifyUI.username.SetPlaceHolder("Usually your e-mail address; empty when no login is needed")
	notifyUI.password = widget.NewPasswordEntry()
	notifyUI.password.OnChanged = func(string) {
		if !notifyUI.loading {
			notifyUI.pwTouched = true
		}
	}
	notifyUI.from = widget.NewEntry()
	notifyUI.from.SetPlaceHolder("Xhin GoAmpp <server@example.com>")
	notifyUI.to = widget.NewEntry()
	notifyUI.to.SetPlaceHolder("you@example.com, colleague@example.com")
	notifyUI.status = widget.NewLabel("")
	notifyUI.status.Wrapping = fyne.TextWrapWord

	notifyUI.save = widget.NewButtonWithIcon("Save", theme.DocumentSaveIcon(), func() { saveMailServer(false) })
	notifyUI.save.Importance = widget.HighImportance
	notifyUI.test = widget.NewButtonWithIcon("Save and send test e-mail", theme.MailSendIcon(), func() { saveMailServer(true) })
	notifyUI.check = widget.NewButtonWithIcon("Test connection", theme.SearchIcon(), testMailConnection)

	label := func(s string) fyne.CanvasObject { return widget.NewLabel(s) }
	form := container.New(layout.NewFormLayout(),
		label("Mail server"), notifyUI.host,
		label("Security"), notifyUI.security,
		label("Port"), minSized(notifyUI.port, 100, 0),
		label("User name"), notifyUI.username,
		label("Password"), notifyUI.password,
		label("From"), notifyUI.from,
		label("To"), notifyUI.to,
	)
	serverCard := newTitledCard("Mail server",
		"Use your own mail server or provider (for example Microsoft 365: smtp.office365.com, STARTTLS 587). The password is encrypted for your Windows account and never stored in plain text. Separate several recipients with commas. Test connection checks the entered settings without saving them or sending an e-mail.",
		nil, container.NewVBox(notifyUI.enabled, form, notifyUI.skipVerify,
			container.NewHBox(notifyUI.check, notifyUI.save, notifyUI.test), notifyUI.status))

	notifyUI.events = container.NewVBox()
	notifyUI.eventsNote = widget.NewLabel("")
	notifyUI.eventsNote.Wrapping = fyne.TextWrapWord
	eventsCard := newTitledCard("What to send", "Choose which events send an e-mail. Changes are saved right away.",
		nil, container.NewVBox(notifyUI.eventsNote, notifyUI.events))

	tabs := container.NewAppTabs(
		container.NewTabItemWithIcon("Mail server", theme.MailComposeIcon(), container.NewVScroll(serverCard)),
		container.NewTabItemWithIcon("What to send", theme.ListIcon(), container.NewVScroll(eventsCard)),
	)
	tabs.OnSelected = func(*container.TabItem) { refreshNotifyEvents() }
	refreshNotificationsPage()
	return nil, tabs
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

func refreshNotificationsPage() {
	if notifyUI.host == nil {
		return
	}
	n, hasPw := core.NotificationSettings()
	notifyUI.loading = true
	notifyUI.enabled.SetChecked(n.Enabled)
	notifyUI.host.SetText(n.Host)
	if i := indexOf(mailSecurityKeys, n.Security); i >= 0 {
		notifyUI.security.SetSelected(mailSecurityLabels[i])
	} else {
		notifyUI.security.SetSelected(mailSecurityLabels[0])
	}
	notifyUI.port.SetText(strconv.Itoa(n.Port))
	notifyUI.skipVerify.SetChecked(n.SkipVerify)
	notifyUI.username.SetText(n.Username)
	notifyUI.password.SetText("")
	if hasPw {
		notifyUI.password.SetPlaceHolder("Saved — type to change, leave empty to keep")
	} else {
		notifyUI.password.SetPlaceHolder("Password")
	}
	notifyUI.pwTouched = false
	notifyUI.from.SetText(n.From)
	notifyUI.to.SetText(strings.Join(n.To, ", "))
	notifyUI.loading = false
	refreshNotifyEvents()
}

func refreshNotifyEvents() {
	if notifyUI.events == nil {
		return
	}
	n, _ := core.NotificationSettings()
	if n.Enabled {
		notifyUI.eventsNote.SetText(fmt.Sprintf("E-mails go to: %s", strings.Join(n.To, ", ")))
	} else {
		notifyUI.eventsNote.SetText("E-mail is off: switch it on and fill in the Mail server tab first.")
	}
	notifyUI.events.Objects = nil
	for _, e := range core.NotifyEvents {
		e := e
		c := widget.NewCheck(e.Label, nil)
		c.SetChecked(core.NotifyEventEnabled(e.Key))
		c.OnChanged = func(on bool) {
			if err := core.SetNotifyEvent(e.Key, on); err != nil {
				notifyUI.eventsNote.SetText("Not saved: " + err.Error())
			}
		}
		notifyUI.events.Add(c)
	}
	notifyUI.events.Refresh()
}

// mailFormValues reads the Mail server tab. The password is nil when the
// field was not touched, so the stored one is kept or used.
func mailFormValues() (config.Notifications, *string, error) {
	n, _ := core.NotificationSettings()
	n.Enabled = notifyUI.enabled.Checked
	n.Host = strings.TrimSpace(notifyUI.host.Text)
	if i := indexOf(mailSecurityLabels, notifyUI.security.Selected); i >= 0 {
		n.Security = mailSecurityKeys[i]
	}
	port, err := strconv.Atoi(strings.TrimSpace(notifyUI.port.Text))
	if err != nil {
		return n, nil, fmt.Errorf("enter a valid port")
	}
	n.Port = port
	n.SkipVerify = notifyUI.skipVerify.Checked
	n.Username = strings.TrimSpace(notifyUI.username.Text)
	n.From = strings.TrimSpace(notifyUI.from.Text)
	to, err := core.ParseRecipients(notifyUI.to.Text)
	if err != nil {
		return n, nil, err
	}
	n.To = to

	var newPw *string
	if notifyUI.pwTouched && notifyUI.password.Text != "" {
		pw := notifyUI.password.Text
		newPw = &pw
	}
	return n, newPw, nil
}

func testMailConnection() {
	n, newPw, err := mailFormValues()
	if err != nil {
		notifyUI.status.SetText("Cannot test: " + err.Error() + ".")
		return
	}
	notifyUI.status.SetText("Testing the connection…")
	notifyUI.check.Disable()
	go func() {
		report, err := core.TestMailConnection(n, newPw)
		fyne.Do(func() {
			notifyUI.check.Enable()
			if err == nil {
				report += "\n\nThe settings work. Press Save to keep them."
			}
			notifyUI.status.SetText(report)
		})
	}()
}

func saveMailServer(sendTest bool) {
	n, newPw, err := mailFormValues()
	if err != nil {
		notifyUI.status.SetText("Not saved: " + err.Error() + ".")
		return
	}
	if err := core.SetNotificationServer(n, newPw); err != nil {
		notifyUI.status.SetText("Not saved: " + err.Error() + ".")
		return
	}
	refreshNotificationsPage()
	if !sendTest {
		notifyUI.status.SetText("Saved.")
		return
	}
	notifyUI.status.SetText("Saved. Sending a test e-mail…")
	notifyUI.test.Disable()
	go func() {
		err := core.SendTestMail()
		fyne.Do(func() {
			notifyUI.test.Enable()
			if err != nil {
				notifyUI.status.SetText("Test e-mail failed: " + err.Error())
				return
			}
			notifyUI.status.SetText("Test e-mail sent to " + strings.Join(n.To, ", ") + ". Check the inbox (and the spam folder).")
		})
	}()
}
