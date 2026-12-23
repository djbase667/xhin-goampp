//go:build windows

package core

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"v1.0.3", "v1.0.2", true},
		{"v1.1.0", "v1.0.9", true},
		{"v2.0.0", "v1.9.9", true},
		{"v1.0.2", "v1.0.2", false},
		{"v1.0.1", "v1.0.2", false},
		{"v1.0.10", "v1.0.9", true},
		{"v1.1.0", "dev", false},
		{"garbage", "v1.0.0", false},
	}
	for _, c := range cases {
		if got := isNewerVersion(c.latest, c.current); got != c.want {
			t.Errorf("isNewerVersion(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestReleaseFromJSON(t *testing.T) {
	js := `{"tag_name":"v1.1.0","html_url":"https://github.com/djbase667/xhin-goampp/releases/tag/v1.1.0",
	"published_at":"2026-12-19T10:00:00Z","assets":[
	 {"name":"xhingoampp-setup-1.1.0.exe","browser_download_url":"https://x/setup.exe","digest":"sha256:aa"},
	 {"name":"xhingoampp-v1.1.0-windows-amd64.zip","browser_download_url":"https://x/zip","digest":"sha256:bb"},
	 {"name":"xhingoampp-mesa-x64.zip","browser_download_url":"https://x/mesa","digest":"sha256:cc"}]}`
	rel, err := releaseFromJSON([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if rel.Tag != "v1.1.0" || rel.ZipURL != "https://x/zip" || rel.Digest != "sha256:bb" || rel.Published.IsZero() {
		t.Fatalf("release = %+v", rel)
	}
	if rel.SetupURL != "https://x/setup.exe" || rel.SetupDigest != "sha256:aa" || rel.SetupName != "xhingoampp-setup-1.1.0.exe" {
		t.Fatalf("setup = %+v", rel)
	}
	if got := setupArgs(`C:\xhingoampp\`, "v1.0.2"); got != `/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /DIR="C:\xhingoampp" /RELAUNCH=1 /FROM=v1.0.2` {
		t.Fatalf("setup args = %s", got)
	}
	if _, err := releaseFromJSON([]byte(`{"tag_name":"v1.1.0","assets":[]}`)); err == nil {
		t.Fatal("release without the zip accepted")
	}
}

func TestVerifyDigest(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(p, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hello"))
	good := "sha256:" + hex.EncodeToString(sum[:])
	if err := verifyDigest(p, good); err != nil {
		t.Fatalf("good digest refused: %v", err)
	}
	if err := verifyDigest(p, "sha256:"+strings.Repeat("0", 64)); err == nil {
		t.Fatal("bad digest accepted")
	}
	if err := verifyDigest(p, ""); err != nil {
		t.Fatalf("missing digest refused: %v", err)
	}
}

func TestExtractAppFromZip(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "rel.zip")
	makeTestZip(t, zipPath, map[string]string{
		"xhingoampp/xhingoampp.exe":       "NEW EXE",
		"xhingoampp/runtime/msvcp140.dll": "DLL",
		"xhingoampp/README.txt":           "readme",
	})
	out := filepath.Join(dir, "xhingoampp.exe.new")
	if err := extractAppFromZip(zipPath, out, dir); err != nil {
		t.Fatal(err)
	}
	if got := readTest(t, out); got != "NEW EXE" {
		t.Errorf("exe = %q", got)
	}
	if got := readTest(t, filepath.Join(dir, "runtime", "msvcp140.dll")); got != "DLL" {
		t.Errorf("runtime dll = %q", got)
	}
	empty := filepath.Join(dir, "empty.zip")
	makeTestZip(t, empty, map[string]string{"x/readme.txt": "x"})
	if err := extractAppFromZip(empty, out, dir); err == nil {
		t.Fatal("zip without exe accepted")
	}
}

func TestSwapExecutable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "xhingoampp.exe")
	writeTestFile(t, dir, "xhingoampp.exe", "OLD")
	writeTestFile(t, dir, "xhingoampp.exe.new", "NEW")
	writeTestFile(t, dir, "xhingoampp.exe.old", "OLDER") // from an earlier update
	if err := swapExecutable(exe, exe+".new"); err != nil {
		t.Fatal(err)
	}
	if got := readTest(t, exe); got != "NEW" {
		t.Errorf("exe = %q", got)
	}
	if got := readTest(t, exe+".old"); got != "OLD" {
		t.Errorf("old = %q", got)
	}
	// A missing new file leaves the current exe in place.
	if err := swapExecutable(exe, exe+".missing"); err == nil {
		t.Fatal("swap with a missing file succeeded")
	}
	if got := readTest(t, exe); got != "NEW" {
		t.Errorf("exe after failed swap = %q", got)
	}
}

// The self-update relies on Windows letting a running program be renamed.
// The test binary is running, so try it on itself and put it back.
func TestRenameRunningExecutable(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	moved := exe + ".old"
	if err := os.Rename(exe, moved); err != nil {
		t.Fatalf("cannot rename the running exe: %v", err)
	}
	if err := os.Rename(moved, exe); err != nil {
		t.Fatalf("cannot rename it back: %v", err)
	}
}

func TestSlotSpecDue(t *testing.T) {
	s := slotSpec{frequency: "weekly", weekday: "thu", clock: "22:00"}
	// 2026-12-10 is a Thursday.
	last := at(10, "09:00").Format(time.RFC3339)
	if s.due(last, at(10, "21:59")) {
		t.Error("due before 22:00")
	}
	if !s.due(last, at(10, "22:00")) {
		t.Error("not due at Thursday 22:00")
	}
	if !s.due(last, at(14, "08:00")) {
		t.Error("missed Thursday not caught up on Monday")
	}
	if s.due(at(10, "22:00").Format(time.RFC3339), at(14, "08:00")) {
		t.Error("due again after it ran")
	}
	if got := s.next(at(11, "12:00")); !got.Equal(at(17, "22:00")) {
		t.Errorf("next after Friday = %v, want Thursday 17 Dec 22:00", got)
	}
	if s.due("", at(10, "23:00")) {
		t.Error("due without a baseline")
	}
}
