//go:build windows

package core

import (
	"testing"
	"time"
)

func TestAppCheckDue(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.Local)
	if !appCheckDue("", now) {
		t.Error("never checked: not due")
	}
	if appCheckDue(now.Add(-23*time.Hour).Format(time.RFC3339), now) {
		t.Error("due after 23 hours")
	}
	if !appCheckDue(now.Add(-24*time.Hour).Format(time.RFC3339), now) {
		t.Error("not due after 24 hours")
	}
}

func TestSamePath(t *testing.T) {
	if !samePath(`C:\xhingoampp\`, `c:\XhinGoAmpp`) || !samePath(`"C:\xhingoampp"`, `C:\xhingoampp`) {
		t.Error("same folder not recognised")
	}
	if samePath("", `C:\xhingoampp`) || samePath(`D:\other`, `C:\xhingoampp`) {
		t.Error("different folders matched")
	}
}
