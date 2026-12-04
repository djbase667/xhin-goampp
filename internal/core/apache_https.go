//go:build windows

package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Apache menu actions for local HTTPS: Enable HTTPS, Disable HTTPS and
// Trust local certificate. The certificate and config logic is in
// apache_https_cert.go.

var apacheHTTPSMu sync.Mutex

func apacheRoot() string     { return filepath.Join(App.BaseDir, "bin", "apache") }
func apacheConfPath() string { return filepath.Join(apacheRoot(), "conf", "httpd.conf") }

// ApacheHTTPSEnabled reports whether the managed HTTPS config is switched on.
func ApacheHTTPSEnabled() bool {
	if App == nil {
		return false
	}
	_, err := os.Stat(tlsPaths(App.BaseDir).marker)
	return err == nil
}

// LocalCAExists reports whether the local CA has been created, which is
// what the "Trust local certificate" menu item needs.
func LocalCAExists() bool {
	if App == nil {
		return false
	}
	_, err := os.Stat(tlsPaths(App.BaseDir).caCert)
	return err == nil
}

// EnableApacheHTTPS creates (or reuses) the local CA and the localhost
// certificate, switches mod_ssl on with an HTTPS vhost on port 443, checks
// the config with "httpd -t" and restarts Apache when it is running. A
// config that fails the check is rolled back. Run it off the UI goroutine.
func EnableApacheHTTPS() {
	apacheHTTPSMu.Lock()
	defer apacheHTTPSMu.Unlock()
	defer UiRefreshServices()

	logf := func(format string, a ...any) { App.AppendLog("[Apache] " + fmt.Sprintf(format, a...)) }
	confPath := apacheConfPath()
	original, err := os.ReadFile(confPath)
	if err != nil {
		logf("HTTPS: Apache is not installed yet — install it first")
		return
	}
	if !httpsManagedInConf(string(original)) {
		if existing := apacheSSLListens(apacheRoot()); len(existing) > 0 {
			logf("HTTPS: httpd.conf already serves HTTPS on port %d (set up by hand); leaving it alone", existing[0].port)
			return
		}
	}

	p := tlsPaths(App.BaseDir)
	now := time.Now()
	ca, caKey, newCA, err := ensureLocalCA(p, now)
	if err != nil {
		logf("HTTPS: creating the local CA failed: %v", err)
		return
	}
	if newCA {
		logf("HTTPS: created %s (%s)", localCAName, p.caCert)
	}
	if issued, err := ensureLeafCert(p, ca, caKey, localHTTPSNames, now); err != nil {
		logf("HTTPS: creating the localhost certificate failed: %v", err)
		return
	} else if issued {
		logf("HTTPS: issued a certificate for %s", strings.Join(localHTTPSNames, ", "))
	}

	docroot := filepath.Join(App.BaseDir, "www")
	if err := os.MkdirAll(filepath.Dir(p.apacheConf), 0o755); err != nil {
		logf("HTTPS: %v", err)
		return
	}
	if err := os.WriteFile(p.apacheConf, []byte(apacheSSLConfText(p, docroot)), 0o644); err != nil {
		logf("HTTPS: writing %s failed: %v", p.apacheConf, err)
		return
	}
	if err := os.WriteFile(confPath, []byte(enableHTTPSInConf(string(original), p.apacheConf)), 0o644); err != nil {
		logf("HTTPS: updating httpd.conf failed: %v", err)
		return
	}
	if out, err := apacheConfigTest(); err != nil {
		_ = os.WriteFile(confPath, original, 0o644)
		logf("HTTPS: Apache rejected the configuration, changes undone: %s", out)
		return
	}
	if err := os.WriteFile(p.marker, []byte(now.Format(time.RFC3339)+"\n"), 0o644); err != nil {
		logf("HTTPS: %v", err)
	}

	logf("HTTPS enabled: https://localhost/")
	if newCA {
		logf("HTTPS: choose \"Trust local certificate\" in the Apache menu to stop browser warnings")
	}
	restartApacheOrHint(logf)
}

// DisableApacheHTTPS removes the managed HTTPS include and restarts Apache
// when it is running. The certificates stay, so enabling again reuses them
// and an earlier "trust" keeps working.
func DisableApacheHTTPS() {
	apacheHTTPSMu.Lock()
	defer apacheHTTPSMu.Unlock()
	defer UiRefreshServices()

	logf := func(format string, a ...any) { App.AppendLog("[Apache] " + fmt.Sprintf(format, a...)) }
	_ = os.Remove(tlsPaths(App.BaseDir).marker)
	confPath := apacheConfPath()
	data, err := os.ReadFile(confPath)
	if err != nil {
		logf("HTTPS disabled")
		return
	}
	if updated := disableHTTPSInConf(string(data)); updated != string(data) {
		if err := os.WriteFile(confPath, []byte(updated), 0o644); err != nil {
			logf("HTTPS: updating httpd.conf failed: %v", err)
			return
		}
	}
	logf("HTTPS disabled")
	restartApacheOrHint(logf)
}

// ensureApacheHTTPS re-adds the managed HTTPS include when HTTPS is switched
// on but httpd.conf lost it — after an Apache update or reinstall, which
// writes a fresh httpd.conf. It runs before Apache starts.
func ensureApacheHTTPS() {
	if !ApacheHTTPSEnabled() {
		return
	}
	apacheHTTPSMu.Lock()
	defer apacheHTTPSMu.Unlock()

	p := tlsPaths(App.BaseDir)
	data, err := os.ReadFile(apacheConfPath())
	if err != nil || httpsManagedInConf(string(data)) {
		return
	}
	if _, err := os.Stat(p.apacheConf); err != nil {
		return
	}
	if _, _, err := loadCertKey(p.leafCert, p.leafKey); err != nil {
		App.AppendLog("[Apache] HTTPS: the localhost certificate is missing; use Enable HTTPS again")
		return
	}
	if err := os.WriteFile(apacheConfPath(), []byte(enableHTTPSInConf(string(data), p.apacheConf)), 0o644); err == nil {
		App.AppendLog("[Apache] HTTPS: restored the HTTPS include in the new httpd.conf")
	}
}

func restartApacheOrHint(logf func(string, ...any)) {
	ms := App.findService("Apache")
	if ms != nil && ms.Service != nil && ms.Service.Running() {
		logf("restarting to apply HTTPS changes")
		RestartService(ms)
		return
	}
	logf("start Apache to use the change")
}

// apacheConfigTest runs "httpd -t" and returns its output on failure.
func apacheConfigTest() (string, error) {
	exe := filepath.Join(apacheRoot(), "bin", "httpd.exe")
	cmd := exec.Command(exe, "-t")
	cmd.Dir = apacheRoot()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// TrustLocalCA adds the local CA to the current user's trusted root
// certificates. Windows itself shows a confirmation dialog first; declining
// it leaves everything unchanged. Run it off the UI goroutine.
func TrustLocalCA() {
	// Windows shows its confirmation dialog on this thread; keep it pinned.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	logf := func(format string, a ...any) { App.AppendLog("[Apache] " + fmt.Sprintf(format, a...)) }
	p := tlsPaths(App.BaseDir)
	ca, err := loadCertPEM(p.caCert)
	if err != nil {
		logf("trust: no local CA yet — use Enable HTTPS first")
		return
	}
	if err := addToUserRootStore(ca.Raw); err != nil {
		logf("trust: %s was not added (%v)", localCAName, err)
		return
	}
	logf("trust: %s is now trusted for your Windows account; restart your browser", localCAName)
}

func addToUserRootStore(der []byte) error {
	name, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return err
	}
	store, err := windows.CertOpenSystemStore(0, name)
	if err != nil {
		return err
	}
	defer windows.CertCloseStore(store, 0)
	ctx, err := windows.CertCreateCertificateContext(windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING, &der[0], uint32(len(der)))
	if err != nil {
		return err
	}
	defer windows.CertFreeCertificateContext(ctx)
	return windows.CertAddCertificateContextToStore(store, ctx, windows.CERT_STORE_ADD_REPLACE_EXISTING, nil)
}
