//go:build windows

package core

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"goampp/internal/packages"
)

// Xhin GoAmpp updates itself from its GitHub releases: it downloads the
// portable zip, checks its SHA-256 against the digest GitHub publishes,
// runs the new exe once with --version to prove it starts, stops the
// services, renames the running exe to xhingoampp.exe.old (Windows allows
// renaming a running program), puts the new one in its place and starts it.
// The new process removes the .old file. No administrator rights are
// needed: the install folder is user-writable.

const (
	appReleaseAPI  = "https://api.github.com/repos/djbase667/xhin-goampp/releases/latest"
	appReleasePage = "https://github.com/djbase667/xhin-goampp/releases/latest"
	// UpdatedFromFlag is passed to the new process: --updated-from=v1.0.2.
	UpdatedFromFlag = "--updated-from="
)

// AppRelease is the newest published Xhin GoAmpp release.
type AppRelease struct {
	Tag       string
	Page      string
	Published time.Time
	ZipName   string
	ZipURL    string
	Digest    string // "sha256:<hex>", when GitHub provides it
	// The installer, used when Xhin GoAmpp was installed with it.
	SetupName   string
	SetupURL    string
	SetupDigest string
}

var (
	appUpdateMu   sync.Mutex
	appReleaseMu  sync.Mutex
	latestRelease AppRelease
	latestErr     error
	latestChecked time.Time
)

// parseSemver reads "v1.2.3" (a leading v and a "-suffix" are optional).
func parseSemver(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// isNewerVersion reports whether latest is a higher version than current.
// A current version that is not a release (a "dev" build) is never older.
func isNewerVersion(latest, current string) bool {
	l, ok1 := parseSemver(latest)
	c, ok2 := parseSemver(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := range 3 {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	Assets      []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

// releaseFromJSON picks the portable Windows zip of a release.
func releaseFromJSON(data []byte) (AppRelease, error) {
	var r ghRelease
	if err := json.Unmarshal(data, &r); err != nil {
		return AppRelease{}, fmt.Errorf("reading the release: %w", err)
	}
	if r.TagName == "" {
		return AppRelease{}, errors.New("the release has no version tag")
	}
	out := AppRelease{Tag: r.TagName, Page: r.HTMLURL, Published: r.PublishedAt}
	want := "xhingoampp-" + r.TagName + "-windows-amd64.zip"
	wantSetup := "xhingoampp-setup-" + strings.TrimPrefix(r.TagName, "v") + ".exe"
	for _, a := range r.Assets {
		switch {
		case strings.EqualFold(a.Name, want):
			out.ZipName, out.ZipURL, out.Digest = a.Name, a.URL, a.Digest
		case strings.EqualFold(a.Name, wantSetup):
			out.SetupName, out.SetupURL, out.SetupDigest = a.Name, a.URL, a.Digest
		}
	}
	if out.ZipURL == "" {
		return out, fmt.Errorf("release %s has no %s", r.TagName, want)
	}
	return out, nil
}

// CheckAppUpdate asks GitHub for the newest release. It reports the release
// and whether it is newer than the running version.
func CheckAppUpdate() (AppRelease, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, appReleaseAPI, nil)
	if err != nil {
		return AppRelease{}, false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "XhinGoAmpp/"+Version)
	resp, err := http.DefaultClient.Do(req)
	if err == nil && resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		err = fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var rel AppRelease
	if err == nil {
		var data []byte
		data, err = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if err == nil {
			rel, err = releaseFromJSON(data)
		}
	}
	appReleaseMu.Lock()
	latestRelease, latestErr, latestChecked = rel, err, time.Now()
	appReleaseMu.Unlock()
	if err != nil {
		return rel, false, err
	}
	return rel, isNewerVersion(rel.Tag, Version), nil
}

// LastAppUpdateCheck returns the result of the last CheckAppUpdate.
func LastAppUpdateCheck() (rel AppRelease, newer bool, checked time.Time, err error) {
	appReleaseMu.Lock()
	defer appReleaseMu.Unlock()
	return latestRelease, latestErr == nil && isNewerVersion(latestRelease.Tag, Version), latestChecked, latestErr
}

// AppReleasesPage is where the user can read about releases.
func AppReleasesPage() string { return appReleasePage }

// verifyDigest checks a file against GitHub's "sha256:<hex>" digest. An
// empty digest (older releases) is accepted.
func verifyDigest(file, digest string) error {
	if digest == "" {
		return nil
	}
	algo, want, ok := strings.Cut(digest, ":")
	if !ok || !strings.EqualFold(algo, "sha256") {
		return fmt.Errorf("unsupported digest %q", digest)
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, want) {
		return fmt.Errorf("the download is damaged (SHA-256 %s, expected %s)", got, want)
	}
	return nil
}

// extractAppFromZip writes the zip's xhingoampp.exe to exeOut and refreshes
// the files in runtime\ next to it.
func extractAppFromZip(zipPath, exeOut, appDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	found := false
	for _, f := range r.File {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		base := path.Base(name)
		switch {
		case strings.EqualFold(base, "xhingoampp.exe") && !f.FileInfo().IsDir():
			if err := writeZipEntry(f, exeOut); err != nil {
				return err
			}
			found = true
		case strings.Contains(strings.ToLower(name), "/runtime/") && strings.HasSuffix(strings.ToLower(base), ".dll"):
			_ = writeZipEntry(f, filepath.Join(appDir, "runtime", base))
		}
	}
	if !found {
		return errors.New("the download contains no xhingoampp.exe")
	}
	return nil
}

func writeZipEntry(f *zip.File, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	tmp := dst + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	_ = os.Remove(dst)
	return os.Rename(tmp, dst)
}

// newExeVersion runs an exe with --version and returns what it prints.
var newExeVersion = func(exe string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--version")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// swapExecutable puts newExe in place of exe, keeping the old one as
// exe.old, and undoes the rename when the second step fails.
func swapExecutable(exe, newExe string) error {
	old := exe + ".old"
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("moving the running program aside: %w", err)
	}
	if err := os.Rename(newExe, exe); err != nil {
		if rerr := os.Rename(old, exe); rerr != nil {
			return fmt.Errorf("installing the new program: %v; restoring the old one also failed: %v", err, rerr)
		}
		return fmt.Errorf("installing the new program: %w", err)
	}
	return nil
}

// CleanupAfterSelfUpdate removes the previous exe a self-update left
// behind. The old process may still be exiting, so it retries briefly.
func CleanupAfterSelfUpdate() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	for _, p := range []string{exe + ".old", exe + ".new"} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		go func(p string) {
			for i := 0; i < 30; i++ {
				if err := os.Remove(p); err == nil || errors.Is(err, os.ErrNotExist) {
					return
				}
				time.Sleep(time.Second)
			}
		}(p)
	}
}

// ApplyAppUpdate downloads and installs rel, then restarts Xhin GoAmpp.
// The running services are stopped first. It returns only on failure;
// on success the app quits after starting the new version.
func ApplyAppUpdate(rel AppRelease) error {
	if !appUpdateMu.TryLock() {
		return errors.New("an update of Xhin GoAmpp is already running")
	}
	defer appUpdateMu.Unlock()
	if !isNewerVersion(rel.Tag, Version) {
		return fmt.Errorf("%s is not newer than %s", rel.Tag, Version)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	appDir := filepath.Dir(exe)
	log := func(s string) { App.AppendLog("[self-update] " + s) }
	if rel.SetupURL != "" && InstalledWithSetup(appDir) {
		return applyViaSetup(rel, appDir, log)
	}

	dlDir := filepath.Join(appDir, "downloads")
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		return err
	}
	zipPath := filepath.Join(dlDir, rel.ZipName)
	log(fmt.Sprintf("downloading Xhin GoAmpp %s", rel.Tag))
	if err := packages.HttpDownload(rel.ZipURL, zipPath, log, nil); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if err := verifyDigest(zipPath, rel.Digest); err != nil {
		os.Remove(zipPath)
		return err
	}
	if rel.Digest != "" {
		log("download verified (SHA-256)")
	}
	newExe := exe + ".new"
	if err := extractAppFromZip(zipPath, newExe, appDir); err != nil {
		return err
	}
	got, err := newExeVersion(newExe)
	if err != nil || !strings.Contains(got, strings.TrimPrefix(rel.Tag, "v")) {
		os.Remove(newExe)
		return fmt.Errorf("the new version did not start correctly (reported %q, %v)", got, err)
	}
	log("new version checked: " + got)

	SetStatus("Stopping services for the update...")
	log("stopping services")
	StopAllServices()
	if err := swapExecutable(exe, newExe); err != nil {
		os.Remove(newExe)
		return err
	}
	log(fmt.Sprintf("installed %s; restarting", rel.Tag))

	var args []string
	for _, a := range os.Args[1:] {
		if a != "--tray" && !strings.HasPrefix(a, UpdatedFromFlag) {
			args = append(args, a)
		}
	}
	args = append(args, UpdatedFromFlag+Version)
	cmd := exec.Command(exe, args...)
	cmd.Dir = appDir
	SetRestarting()
	if err := cmd.Start(); err != nil {
		// The new exe is in place; the user can start it by hand.
		return fmt.Errorf("the update is installed, but starting it failed: %w; start Xhin GoAmpp again", err)
	}
	UiQuit()
	return nil
}
