//go:build windows

package core

import (
	"strings"
	"testing"
	"time"

	"goampp/internal/config"
)

func TestParseRecipients(t *testing.T) {
	got, err := parseRecipients(" a@x.be, Bob <b@y.be>; c@z.be\n")
	if err != nil || strings.Join(got, ",") != "a@x.be,b@y.be,c@z.be" {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := parseRecipients("not-an-address"); err == nil {
		t.Fatal("invalid address accepted")
	}
}

func TestBuildMailMessage(t *testing.T) {
	msg := string(buildMailMessage(`"Xhin GoAmpp" <noreply@x.be>`, []string{"a@x.be", "b@y.be"},
		"2 updates — é", "Apache 2.4.62 → 2.4.63\nPHP 8.6.0 → 8.6.1", time.Date(2026, 12, 17, 22, 0, 0, 0, time.UTC)))
	for _, want := range []string{
		"From: \"Xhin GoAmpp\" <noreply@x.be>\r\n",
		"To: a@x.be, b@y.be\r\n",
		"Subject: =?utf-8?q?2_updates_=E2=80=94_=C3=A9?=\r\n",
		"Content-Type: text/plain; charset=utf-8\r\n",
		"Content-Transfer-Encoding: quoted-printable\r\n",
		"Apache 2.4.62 =E2=86=92 2.4.63\r\nPHP",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message misses %q:\n%s", want, msg)
		}
	}
}

func TestMailServerValidate(t *testing.T) {
	ok := mailServer{Host: "smtp.x.be", Port: 587, Security: "starttls", From: "a@x.be"}
	if err := ok.validate([]string{"b@x.be"}); err != nil {
		t.Fatal(err)
	}
	if ok.validate(nil) == nil {
		t.Error("no recipients accepted")
	}
	bad := ok
	bad.From = "nope"
	if bad.validate([]string{"b@x.be"}) == nil {
		t.Error("bad sender accepted")
	}
}

func TestEventDefaults(t *testing.T) {
	n := config.Notifications{}
	if !eventEnabled(n, "updates") || eventEnabled(n, "backup_ok") {
		t.Fatal("defaults wrong")
	}
	n.Events = map[string]bool{"updates": false, "backup_ok": true}
	if eventEnabled(n, "updates") || !eventEnabled(n, "backup_ok") {
		t.Fatal("explicit choices ignored")
	}
}

// DPAPI only exists on Windows; the stored text must not contain the
// password and must decrypt back to it.
func TestPasswordProtection(t *testing.T) {
	enc, err := protectString("S3cret!pässword")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "S3cret") {
		t.Fatal("password stored in plain text")
	}
	dec, err := unprotectString(enc)
	if err != nil || dec != "S3cret!pässword" {
		t.Fatalf("decrypted %q, %v", dec, err)
	}
	if _, err := unprotectString("bm90IGRwYXBp"); err == nil {
		t.Fatal("garbage decrypted")
	}
}
