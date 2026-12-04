//go:build windows

package core

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, base, rel, body string) {
	t.Helper()
	p := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func relNames(files []configFile) []string {
	var out []string
	for _, f := range files {
		out = append(out, filepath.ToSlash(f.rel))
	}
	return out
}

func TestCollectConfigFilesApache(t *testing.T) {
	base := t.TempDir()
	writeTestFile(t, base, "bin/apache/conf/httpd.conf", "Listen 80")
	writeTestFile(t, base, "bin/apache/conf/extra/httpd-ssl.conf", "#")
	writeTestFile(t, base, "conf/apache/vhosts.conf", "#")
	writeTestFile(t, base, "conf/apache/xhin-ssl.conf", "#")
	writeTestFile(t, base, "conf/ssl/localhost.key", "PRIVATE") // outside the set anyway
	writeTestFile(t, base, "bin/apache/conf/ssl/server.key", "PRIVATE")
	writeTestFile(t, base, "bin/apache/bin/httpd.exe", "binary") // not config

	got := relNames(collectConfigFiles(base, configBackupSets[0]))
	want := []string{
		"bin/apache/conf/extra/httpd-ssl.conf",
		"bin/apache/conf/httpd.conf",
		"conf/apache/vhosts.conf",
		"conf/apache/xhin-ssl.conf",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
}

func TestCollectConfigFilesMissing(t *testing.T) {
	base := t.TempDir()
	writeTestFile(t, base, "bin/mysql/data/my.ini", "[mysqld]")
	set := configSet{"MySQL", []string{"bin/mysql/my.ini", "bin/mysql/data/my.ini"}}
	if got := relNames(collectConfigFiles(base, set)); !slices.Equal(got, []string{"bin/mysql/data/my.ini"}) {
		t.Fatalf("files = %v", got)
	}
	if got := collectConfigFiles(base, configSet{"Redis", []string{"bin/redis/redis.windows.conf"}}); len(got) != 0 {
		t.Fatalf("not installed but found %v", got)
	}
}

func TestWriteConfigBackupKeepAndOverwrite(t *testing.T) {
	base := t.TempDir()
	writeTestFile(t, base, "bin/php/php.ini", "memory_limit=128M")
	set := configSet{"PHP-FPM", []string{"bin/php/php.ini"}}
	pkgDir := configPackageDir(base, set.name)
	t0 := time.Date(2026, 12, 4, 16, 0, 0, 0, time.Local)

	first, err := writeConfigBackup(pkgDir, set.name, collectConfigFiles(base, set), false, t0)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(first, "bin", "php", "php.ini")); err != nil || string(b) != "memory_limit=128M" {
		t.Fatalf("copied php.ini = %q, %v", b, err)
	}
	manifest, _ := os.ReadFile(filepath.Join(first, configManifest))
	if !strings.Contains(string(manifest), "bin/php/php.ini") {
		t.Fatalf("manifest misses the file:\n%s", manifest)
	}

	// Keep both: two runs.
	writeTestFile(t, base, "bin/php/php.ini", "memory_limit=512M")
	if _, err := writeConfigBackup(pkgDir, set.name, collectConfigFiles(base, set), false, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if runs := configBackupRuns(pkgDir); len(runs) != 2 {
		t.Fatalf("keep both: runs = %v", runs)
	}

	// Overwrite: the newest run is replaced, the older one stays.
	third, err := writeConfigBackup(pkgDir, set.name, collectConfigFiles(base, set), true, t0.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	runs := configBackupRuns(pkgDir)
	want := []string{filepath.Base(third), filepath.Base(first)}
	if !slices.Equal(runs, want) {
		t.Fatalf("overwrite: runs = %v, want %v", runs, want)
	}

	// Two backups in the same second still get separate folders.
	if _, err := writeConfigBackup(pkgDir, set.name, collectConfigFiles(base, set), false, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if runs := configBackupRuns(pkgDir); len(runs) != 3 {
		t.Fatalf("same second: runs = %v", runs)
	}
}

func TestWriteConfigBackupNothing(t *testing.T) {
	if _, err := writeConfigBackup(t.TempDir(), "Redis", nil, false, time.Now()); err == nil {
		t.Fatal("empty backup accepted")
	}
}
