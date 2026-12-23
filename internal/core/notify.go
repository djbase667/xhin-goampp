//go:build windows

package core

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"goampp/internal/config"
)

// E-mail notifications through the user's own mail server. The password is
// encrypted with Windows DPAPI, so config.json never holds it in plain text
// and only the same Windows account can read it back.

// NotifyEvent is one kind of notification the user can switch on or off.
type NotifyEvent struct {
	Key     string
	Label   string
	Default bool
}

// NotifyEvents lists the notifications, in the order the page shows them.
var NotifyEvents = []NotifyEvent{
	{"app_update", "A new Xhin GoAmpp version is available (daily check)", true},
	{"updates", "New versions found by the automatic update check", true},
	{"app_updated", "Xhin GoAmpp updated itself", true},
	{"backup_failed", "A MySQL backup failed", true},
	{"backup_ok", "A MySQL backup succeeded", false},
	{"schedule", "The schedule started or stopped the web stack", false},
}

var notifyMu sync.Mutex

// NotificationSettings returns the saved settings with defaults filled in.
// The password is never returned; HasPassword says whether one is stored.
func NotificationSettings() (n config.Notifications, hasPassword bool) {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	n = App.Cfg.Settings.Notifications
	n.To = slices.Clone(n.To)
	hasPassword = n.Password != ""
	n.Password = ""
	if n.Security == "" {
		n.Security = mailSecurityStartTLS
	}
	if n.Port == 0 {
		n.Port = defaultMailPort(n.Security)
	}
	return n, hasPassword
}

// NotifyEventEnabled reports whether a kind of notification is switched on.
func NotifyEventEnabled(key string) bool {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	return eventEnabled(App.Cfg.Settings.Notifications, key)
}

func eventEnabled(n config.Notifications, key string) bool {
	if v, ok := n.Events[key]; ok {
		return v
	}
	for _, e := range NotifyEvents {
		if e.Key == key {
			return e.Default
		}
	}
	return false
}

// SetNotificationServer saves the mail server settings. newPassword nil
// keeps the stored password; an empty string removes it.
func SetNotificationServer(n config.Notifications, newPassword *string) error {
	if n.Enabled {
		if err := mailServerFrom(n, "").validate(n.To); err != nil {
			return err
		}
	}
	notifyMu.Lock()
	defer notifyMu.Unlock()
	before := App.Cfg.Settings.Notifications
	n.Events = before.Events
	n.Password = before.Password
	if newPassword != nil {
		if *newPassword == "" {
			n.Password = ""
		} else {
			enc, err := protectString(*newPassword)
			if err != nil {
				return fmt.Errorf("encrypting the password: %w", err)
			}
			n.Password = enc
		}
	}
	App.Cfg.Settings.Notifications = n
	if err := config.SaveConfig(App.BaseDir, App.Cfg); err != nil {
		App.Cfg.Settings.Notifications = before
		return err
	}
	return nil
}

// SetNotifyEvent switches one kind of notification on or off.
func SetNotifyEvent(key string, on bool) error {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	n := &App.Cfg.Settings.Notifications
	before := n.Events
	events := make(map[string]bool, len(before)+1)
	for k, v := range before {
		events[k] = v
	}
	events[key] = on
	n.Events = events
	if err := config.SaveConfig(App.BaseDir, App.Cfg); err != nil {
		n.Events = before
		return err
	}
	return nil
}

func mailServerFrom(n config.Notifications, password string) mailServer {
	port := n.Port
	if port == 0 {
		port = defaultMailPort(n.Security)
	}
	return mailServer{
		Host: strings.TrimSpace(n.Host), Port: port, Security: n.Security, SkipVerify: n.SkipVerify,
		Username: strings.TrimSpace(n.Username), Password: password, From: strings.TrimSpace(n.From),
	}
}

func notifySubject(subject string) string {
	host, _ := os.Hostname()
	if host == "" {
		return "[Xhin GoAmpp] " + subject
	}
	return fmt.Sprintf("[Xhin GoAmpp @ %s] %s", host, subject)
}

func sendWithSettings(n config.Notifications, subject, body string) error {
	password := ""
	if n.Password != "" {
		p, err := unprotectString(n.Password)
		if err != nil {
			return errors.New("the stored mail password cannot be read on this Windows account; enter it again")
		}
		password = p
	}
	host, _ := os.Hostname()
	footer := fmt.Sprintf("\n\n--\nSent by Xhin GoAmpp %s on %s, %s.", Version, host, time.Now().Format("Mon 2 Jan 2006 15:04"))
	return sendMail(mailServerFrom(n, password), n.To, notifySubject(subject), body+footer, time.Now())
}

// SendTestMail sends a test message with the saved settings.
func SendTestMail() error {
	notifyMu.Lock()
	n := App.Cfg.Settings.Notifications
	notifyMu.Unlock()
	if strings.TrimSpace(n.Host) == "" {
		return errors.New("save the mail server settings first")
	}
	err := sendWithSettings(n, "Test message",
		"This is a test message from Xhin GoAmpp.\n\nIf you can read this, e-mail notifications work.")
	if err != nil {
		App.AppendLog("[notify] test mail failed: " + err.Error())
		return err
	}
	App.AppendLog("[notify] test mail sent to " + strings.Join(n.To, ", "))
	return nil
}

// Notify sends a notification in the background when e-mail is switched on
// and the event is selected. Failures only go to the log.
func Notify(event, subject, body string) {
	notifyMu.Lock()
	n := App.Cfg.Settings.Notifications
	on := n.Enabled && eventEnabled(n, event)
	notifyMu.Unlock()
	if !on {
		return
	}
	go func() {
		if err := sendWithSettings(n, subject, body); err != nil {
			App.AppendLog(fmt.Sprintf("[notify] %q not sent: %v", subject, err))
			return
		}
		App.AppendLog(fmt.Sprintf("[notify] sent %q", subject))
	}()
}

// ---- Windows DPAPI ----

const cryptprotectUIForbidden = 0x1

func protectString(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	in := []byte(s)
	inBlob := windows.DataBlob{Size: uint32(len(in)), Data: &in[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&inBlob, nil, nil, 0, nil, cryptprotectUIForbidden, &out); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return base64.StdEncoding.EncodeToString(unsafe.Slice(out.Data, out.Size)), nil
}

func unprotectString(enc string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil || len(raw) == 0 {
		return "", errors.New("invalid stored value")
	}
	inBlob := windows.DataBlob{Size: uint32(len(raw)), Data: &raw[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&inBlob, nil, nil, 0, nil, cryptprotectUIForbidden, &out); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return string(unsafe.Slice(out.Data, out.Size)), nil
}

// ParseRecipients splits and checks a comma-separated list of addresses.
func ParseRecipients(s string) ([]string, error) { return parseRecipients(s) }

// TestMailConnection checks the mail settings as entered on the page, saved
// or not: connect, encrypt, log in and have the sender and recipients
// accepted, without sending anything. newPassword nil uses the stored
// password. The report lists every step, and the failing one last.
func TestMailConnection(n config.Notifications, newPassword *string) (string, error) {
	password := ""
	if newPassword != nil {
		password = *newPassword
	} else {
		notifyMu.Lock()
		stored := App.Cfg.Settings.Notifications.Password
		notifyMu.Unlock()
		if stored != "" {
			p, err := unprotectString(stored)
			if err != nil {
				return "FAILED: the stored password cannot be read on this Windows account; type it again", err
			}
			password = p
		}
	}
	if n.Port == 0 {
		n.Port = defaultMailPort(n.Security)
	}
	steps, err := testMailConnection(mailServerFrom(n, password), n.To)
	lines := make([]string, 0, len(steps)+1)
	for _, s := range steps {
		lines = append(lines, "OK: "+s)
	}
	if err != nil {
		lines = append(lines, "FAILED: "+err.Error())
		App.AppendLog("[notify] connection test failed: " + err.Error())
	} else {
		App.AppendLog("[notify] connection test OK")
	}
	return strings.Join(lines, "\n"), err
}
