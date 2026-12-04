//go:build windows

package core

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"goampp/internal/config"
	"goampp/internal/vhost"
)

// On-demand backups of the configuration files of each installed package,
// under <base>/backups/config/<package>/<date_time>/. Each run copies the
// files with their path relative to the Xhin GoAmpp folder and writes a
// manifest.txt naming where every file came from. Private keys under
// conf/ssl are never copied.

const (
	configManifest   = "manifest.txt"
	hostsToken       = "{hosts}"
	configMaxFileLen = 4 << 20 // skip anything this large; config files are small
)

type configSet struct {
	name     string
	patterns []string // relative to the base folder; "dir/**" is the whole tree
}

// configBackupSets lists what belongs to each package. Services with a
// ConfigFile that are not listed here get a set with just that file.
var configBackupSets = []configSet{
	{"Apache", []string{"bin/apache/conf/**", "conf/apache/**"}},
	{"Nginx", []string{"bin/nginx/conf/**", "conf/nginx/**"}},
	{"PHP-FPM", []string{"bin/php/php.ini"}},
	{"MySQL", []string{"bin/mysql/my.ini", "bin/mysql/data/my.ini"}},
	{"PostgreSQL", []string{
		"bin/pgsql/data/postgresql.conf", "bin/pgsql/data/postgresql.auto.conf",
		"bin/pgsql/data/pg_hba.conf", "bin/pgsql/data/pg_ident.conf",
	}},
	{"Redis", []string{"bin/redis/redis.windows.conf", "bin/redis/redis.windows-service.conf"}},
	{"phpMyAdmin", []string{"www/phpmyadmin/config.inc.php"}},
	{"Xhin GoAmpp", []string{"config.json", hostsToken}},
}

type configFile struct {
	src string // absolute path
	rel string // path inside the backup run
}

// ConfigBackupInfo is one package row on the Backup page.
type ConfigBackupInfo struct {
	Name    string
	Files   int
	Last    time.Time
	HasLast bool
}

var configBackupMu sync.Mutex

// collectConfigFiles resolves a set to the files that exist right now.
func collectConfigFiles(baseDir string, set configSet) []configFile {
	var out []configFile
	seen := map[string]bool{}
	add := func(src, rel string) {
		key := strings.ToLower(filepath.Clean(src))
		if seen[key] {
			return
		}
		fi, err := os.Stat(src)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > configMaxFileLen {
			return
		}
		seen[key] = true
		out = append(out, configFile{src: src, rel: filepath.FromSlash(rel)})
	}
	for _, p := range set.patterns {
		switch {
		case p == hostsToken:
			add(vhost.DefaultHostsFile(), "windows/hosts")
		case strings.HasSuffix(p, "/**"):
			root := strings.TrimSuffix(p, "/**")
			_ = filepath.WalkDir(filepath.Join(baseDir, filepath.FromSlash(root)), func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() && strings.EqualFold(d.Name(), "ssl") {
					return filepath.SkipDir // certificates and private keys stay out
				}
				if !d.IsDir() {
					if rel, err := filepath.Rel(baseDir, path); err == nil {
						add(path, filepath.ToSlash(rel))
					}
				}
				return nil
			})
		default:
			add(filepath.Join(baseDir, filepath.FromSlash(p)), p)
		}
	}
	slices.SortFunc(out, func(a, b configFile) int { return strings.Compare(a.rel, b.rel) })
	return out
}

func configSetsFor(services []*ManagedService, baseDir string) []configSet {
	sets := slices.Clone(configBackupSets)
	for _, ms := range services {
		if ms == nil || ms.Conf == nil || ms.Conf.ConfigFile == "" {
			continue
		}
		if slices.ContainsFunc(sets, func(s configSet) bool { return s.name == ms.Conf.Name }) {
			continue
		}
		path := config.ExpandPath(ms.Conf.ConfigFile, baseDir)
		rel, err := filepath.Rel(baseDir, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		sets = append(sets, configSet{ms.Conf.Name, []string{filepath.ToSlash(rel)}})
	}
	return sets
}

func configBackupRoot(baseDir string) string {
	return filepath.Join(baseDir, "backups", "config")
}

func configPackageDir(baseDir, name string) string {
	return filepath.Join(configBackupRoot(baseDir), strings.ReplaceAll(name, " ", "-"))
}

// configBackupRuns lists a package's backup runs, newest first. Only folders
// this feature made (dated name plus manifest) count.
func configBackupRuns(pkgDir string) []string {
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return nil
	}
	var runs []string
	for _, e := range entries {
		if e.IsDir() && backupRunDirRe.MatchString(e.Name()) {
			if _, err := os.Stat(filepath.Join(pkgDir, e.Name(), configManifest)); err == nil {
				runs = append(runs, e.Name())
			}
		}
	}
	slices.Sort(runs)
	slices.Reverse(runs)
	return runs
}

// writeConfigBackup copies files into a new run folder under pkgDir and,
// when overwrite is set, removes the run that was newest before it. The
// old run is removed only after the new one is complete.
func writeConfigBackup(pkgDir, name string, files []configFile, overwrite bool, now time.Time) (string, error) {
	if len(files) == 0 {
		return "", errors.New("no configuration files found for " + name)
	}
	previous := configBackupRuns(pkgDir)
	runName := now.Format(backupRunLayout)
	if len(previous) > 0 && previous[0] >= runName {
		runName = now.Add(time.Second).Format(backupRunLayout) // same second as the last run
	}
	dir := filepath.Join(pkgDir, runName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	var manifest strings.Builder
	fmt.Fprintf(&manifest, "Xhin GoAmpp configuration backup of %s, %s\r\n\r\n", name, now.Format("Mon 2 Jan 2006 15:04:05"))
	for _, f := range files {
		if err := copyConfigFile(f.src, filepath.Join(dir, f.rel)); err != nil {
			_ = os.RemoveAll(dir)
			return "", fmt.Errorf("copying %s: %w", f.src, err)
		}
		fmt.Fprintf(&manifest, "%s\t<- %s\r\n", filepath.ToSlash(f.rel), f.src)
	}
	manifest.WriteString("\r\nTo restore a file, copy it back to the path after the arrow while the service is stopped.\r\n")
	if err := os.WriteFile(filepath.Join(dir, configManifest), []byte(manifest.String()), 0o644); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if overwrite && len(previous) > 0 {
		if err := os.RemoveAll(filepath.Join(pkgDir, previous[0])); err != nil {
			return dir, fmt.Errorf("new backup written, but the previous one could not be removed: %w", err)
		}
	}
	return dir, nil
}

func copyConfigFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if fi, err := os.Stat(src); err == nil {
		_ = os.Chtimes(dst, fi.ModTime(), fi.ModTime())
	}
	return nil
}

// ---- used by the GUI ----

// ConfigBackupPackages lists the packages that have configuration files
// right now, with their latest backup.
func ConfigBackupPackages() []ConfigBackupInfo {
	var out []ConfigBackupInfo
	for _, set := range configSetsFor(App.Services, App.BaseDir) {
		files := collectConfigFiles(App.BaseDir, set)
		if len(files) == 0 {
			continue
		}
		info := ConfigBackupInfo{Name: set.name, Files: len(files)}
		if runs := configBackupRuns(configPackageDir(App.BaseDir, set.name)); len(runs) > 0 {
			if t, err := time.ParseInLocation(backupRunLayout, runs[0], time.Local); err == nil {
				info.Last, info.HasLast = t, true
			}
		}
		out = append(out, info)
	}
	return out
}

// ConfigBackupInfoFor returns the row for one package, if it has files.
func ConfigBackupInfoFor(name string) (ConfigBackupInfo, bool) {
	for _, info := range ConfigBackupPackages() {
		if info.Name == name {
			return info, true
		}
	}
	return ConfigBackupInfo{}, false
}

// ConfigBackupFolder is the folder that holds every package's backups.
func ConfigBackupFolder() string { return configBackupRoot(App.BaseDir) }

// BackupConfigFiles backs up one package's configuration files. With
// overwrite the previous backup is replaced, otherwise it is kept.
func BackupConfigFiles(name string, overwrite bool) (string, error) {
	configBackupMu.Lock()
	defer configBackupMu.Unlock()
	for _, set := range configSetsFor(App.Services, App.BaseDir) {
		if set.name != name {
			continue
		}
		files := collectConfigFiles(App.BaseDir, set)
		dir, err := writeConfigBackup(configPackageDir(App.BaseDir, name), name, files, overwrite, time.Now())
		if err != nil {
			App.AppendLog(fmt.Sprintf("[config backup] %s: %v", name, err))
			return dir, err
		}
		how := "added as a new backup"
		if overwrite {
			how = "replaced the previous backup"
		}
		App.AppendLog(fmt.Sprintf("[config backup] %s: %d file(s) saved to %s (%s)", name, len(files), dir, how))
		return dir, nil
	}
	return "", fmt.Errorf("unknown package %q", name)
}
