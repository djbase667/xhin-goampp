//go:build windows

package core

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goampp/internal/packages"
)

func makeTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func readTest(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

func TestMatchUpdatePattern(t *testing.T) {
	cases := []struct {
		rel  string
		pats []string
		want bool
	}{
		{"conf/httpd.conf", []string{"conf/**"}, true},
		{"conf/extra/httpd-ssl.conf", []string{"conf/**"}, true},
		{"Conf/SSL/server.key", []string{"conf/**"}, true},
		{"confx/a", []string{"conf/**"}, false},
		{"bin/httpd.exe", []string{"conf/**"}, false},
		{"php.ini", []string{"php.ini"}, true},
		{"php.ini-development", []string{"php.ini"}, false},
		{"my-large.ini", []string{"my-*.ini"}, true},
	}
	for _, c := range cases {
		if got := matchUpdatePattern(c.rel, c.pats); got != c.want {
			t.Errorf("match(%q, %v) = %v, want %v", c.rel, c.pats, got, c.want)
		}
	}
}

// A full Apache update: the user's conf tree (including own certificates)
// survives, a file new in the update is installed, a post-install step that
// rewrites httpd.conf is undone, and the record holds both sides.
func TestApacheUpdateKeepsConfiguration(t *testing.T) {
	base := t.TempDir()
	pkg := filepath.Join(base, "bin", "apache")
	write := func(rel, body string) { writeTestFile(t, pkg, rel, body) }
	write("conf/httpd.conf", "DocumentRoot \"D:/sites\"\nServerName dev.local:80\n")
	write("conf/extra/httpd-ssl.conf", "Listen 443 # mine\n")
	write("conf/ssl/server.key", "MY PRIVATE KEY")
	write("conf/ssl/server.crt", "MY CERT")
	write("conf/my-own.conf", "# only mine\n")
	write("bin/httpd.exe", "old binary")

	zipPath := filepath.Join(base, "httpd-new.zip")
	makeTestZip(t, zipPath, map[string]string{
		"Apache24/bin/httpd.exe":             "new binary",
		"Apache24/conf/httpd.conf":           "DocumentRoot \"${SRVROOT}/htdocs\"\n#ServerName www.example.com:80\n",
		"Apache24/conf/extra/httpd-ssl.conf": "Listen 443\n",
		"Apache24/conf/extra/httpd-new.conf": "# new feature\n",
		"Apache24/conf/mime.types":           "text/html html\n",
		"Apache24/conf/ssl/default-cert.pem": "SHIPPED CERT",
	})
	// The user's mime.types equals the new default, so it is reported as same.
	write("conf/mime.types", "text/html html\n")

	set := updatePreserveSets["Apache"]
	snaps, err := snapshotPackageConfig(pkg, set.preserve, nil, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 6 {
		t.Fatalf("snapshot has %d files, want 6", len(snaps))
	}

	record := filepath.Join(base, "record")
	if err := writeUpdateRecord(record, "Apache", "2.4.62", "2.4.63", snaps, zipPath, "Apache24/", set.defaults); err != nil {
		t.Fatal(err)
	}

	// The update itself, then a post-install step like Apache's.
	if err := packages.ExtractZip(zipPath, pkg, "Apache24/", nil); err != nil {
		t.Fatal(err)
	}
	write("conf/httpd.conf", "DocumentRoot \"C:/xhingoampp/www\"\nServerName localhost:80\n")
	if err := restoreUpdateFiles(snaps); err != nil {
		t.Fatal(err)
	}

	if got := readTest(t, filepath.Join(pkg, "conf", "httpd.conf")); !strings.Contains(got, "D:/sites") || !strings.Contains(got, "dev.local") {
		t.Errorf("httpd.conf not kept: %q", got)
	}
	if got := readTest(t, filepath.Join(pkg, "conf", "extra", "httpd-ssl.conf")); got != "Listen 443 # mine\n" {
		t.Errorf("httpd-ssl.conf not kept: %q", got)
	}
	if got := readTest(t, filepath.Join(pkg, "conf", "ssl", "server.key")); got != "MY PRIVATE KEY" {
		t.Errorf("own key not kept: %q", got)
	}
	if got := readTest(t, filepath.Join(pkg, "conf", "my-own.conf")); got != "# only mine\n" {
		t.Errorf("own file lost: %q", got)
	}
	if got := readTest(t, filepath.Join(pkg, "conf", "extra", "httpd-new.conf")); got != "# new feature\n" {
		t.Errorf("new default file not installed: %q", got)
	}
	if got := readTest(t, filepath.Join(pkg, "bin", "httpd.exe")); got != "new binary" {
		t.Errorf("binary not updated: %q", got)
	}

	// Record: your-config without secrets, new-defaults clean, README lists.
	if got := readTest(t, filepath.Join(record, "your-config", "conf", "httpd.conf")); !strings.Contains(got, "D:/sites") {
		t.Errorf("record your-config httpd.conf = %q", got)
	}
	if got := readTest(t, filepath.Join(record, "new-defaults", "conf", "httpd.conf")); !strings.Contains(got, "${SRVROOT}/htdocs") {
		t.Errorf("record new-defaults httpd.conf = %q", got)
	}
	for _, p := range []string{
		filepath.Join(record, "your-config", "conf", "ssl", "server.key"),
		filepath.Join(record, "your-config", "conf", "ssl", "server.crt"),
		filepath.Join(record, "new-defaults", "conf", "ssl", "default-cert.pem"),
		filepath.Join(record, "new-defaults", "bin", "httpd.exe"),
	} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("record must not contain %s", p)
		}
	}
	readme := readTest(t, filepath.Join(record, "README.txt"))
	for _, want := range []string{
		"From: 2.4.62", "To:   2.4.63",
		"Defaults that differ from your files (your version is in use) (2):", "conf/httpd.conf", "conf/extra/httpd-ssl.conf",
		"New in this version (installed as shipped) (1):", "conf/extra/httpd-new.conf",
		"1 other file(s) are identical", "2 certificate/key file(s) were kept in place",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README misses %q:\n%s", want, readme)
		}
	}
}

func TestPHPUpdateKeepsIni(t *testing.T) {
	base := t.TempDir()
	pkg := filepath.Join(base, "bin", "php")
	writeTestFile(t, pkg, "php.ini", "display_errors = On\n")
	zipPath := filepath.Join(base, "php.zip")
	makeTestZip(t, zipPath, map[string]string{
		"php-cgi.exe":         "new",
		"php.ini-development": "display_errors = On ; dev\n",
		"php.ini-production":  "display_errors = Off\n",
	})
	set := updatePreserveSets["PHP-FPM"]
	snaps, err := snapshotPackageConfig(pkg, set.preserve, []string{filepath.Join(pkg, "php.ini")}, func(string) {})
	if err != nil || len(snaps) != 1 {
		t.Fatalf("snapshot = %d files, %v; want 1 (no duplicate)", len(snaps), err)
	}
	record := filepath.Join(base, "record")
	if err := writeUpdateRecord(record, "PHP-FPM", "8.6.0", "8.6.1", snaps, zipPath, "", set.defaults); err != nil {
		t.Fatal(err)
	}
	if err := packages.ExtractZip(zipPath, pkg, "", nil); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, pkg, "php.ini", "display_errors = Off\n") // post-install patch
	if err := restoreUpdateFiles(snaps); err != nil {
		t.Fatal(err)
	}
	if got := readTest(t, filepath.Join(pkg, "php.ini")); got != "display_errors = On\n" {
		t.Errorf("php.ini = %q", got)
	}
	if got := readTest(t, filepath.Join(record, "new-defaults", "php.ini-production")); got != "display_errors = Off\n" {
		t.Errorf("defaults php.ini-production = %q", got)
	}
}
