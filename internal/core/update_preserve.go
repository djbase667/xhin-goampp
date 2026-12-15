//go:build windows

package core

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"goampp/internal/packages"
)

// Package updates keep the user's configuration. Before the new files are
// extracted, every configuration file of the package is read into memory;
// after the update (and its post-install step) those files are written back
// over the clean ones from the new version. Files the new version adds stay.
//
// Each update also leaves a record in backups/updates/<package>/<date_time>/:
//   your-config/   the configuration as it was before the update
//   new-defaults/  the clean configuration files shipped with the new version
//   README.txt     versions, and which defaults differ from your files
// Private keys and certificates are restored in place but never copied into
// that record.

type updatePreserveSet struct {
	// preserve lists files relative to the package folder that are kept
	// across an update; "dir/**" is a whole folder tree, other entries may
	// use * and ? wildcards.
	preserve []string
	// defaults lists files of the new package, relative to its root, saved
	// for comparison.
	defaults []string
}

var updatePreserveSets = map[string]updatePreserveSet{
	"Apache":     {preserve: []string{"conf/**"}, defaults: []string{"conf/**"}},
	"Nginx":      {preserve: []string{"conf/**"}, defaults: []string{"conf/**"}},
	"PHP-FPM":    {preserve: []string{"php.ini"}, defaults: []string{"php.ini-development", "php.ini-production"}},
	"MySQL":      {preserve: []string{"my.ini", "my.cnf", "data/my.ini", "data/my.cnf"}, defaults: []string{"my.ini", "my-*.ini", "my.cnf"}},
	"Redis":      {preserve: []string{"redis.windows.conf", "redis.windows-service.conf"}, defaults: []string{"redis.windows.conf", "redis.windows-service.conf"}},
	"phpMyAdmin": {preserve: []string{"config.inc.php"}, defaults: []string{"config.sample.inc.php"}},
}

const (
	updateSnapshotMaxFile = 32 << 20
	updateRecordYours     = "your-config"
	updateRecordDefaults  = "new-defaults"
)

type updateFileSnapshot struct {
	path    string // absolute
	rel     string // relative to the package folder, forward slashes; "" when outside it
	data    []byte
	mode    os.FileMode
	modTime time.Time
}

// matchUpdatePattern reports whether rel (forward slashes) matches one of
// the patterns. Windows paths are case-insensitive, so matching is too.
func matchUpdatePattern(rel string, patterns []string) bool {
	rel = strings.ToLower(rel)
	for _, p := range patterns {
		p = strings.ToLower(p)
		if root, ok := strings.CutSuffix(p, "/**"); ok {
			if strings.HasPrefix(rel, root+"/") {
				return true
			}
			continue
		}
		if ok, _ := path.Match(p, rel); ok {
			return true
		}
	}
	return false
}

// snapshotPackageConfig reads the files that patterns name under pkgDir,
// plus the extra absolute paths, into memory.
func snapshotPackageConfig(pkgDir string, patterns, extra []string, log func(string)) ([]updateFileSnapshot, error) {
	var snaps []updateFileSnapshot
	seen := map[string]bool{}
	add := func(abs string) error {
		abs = filepath.Clean(abs)
		key := strings.ToLower(abs)
		if seen[key] {
			return nil
		}
		info, err := os.Stat(abs)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > updateSnapshotMaxFile {
			log(fmt.Sprintf("  not preserving %s: larger than %d MB", abs, updateSnapshotMaxFile>>20))
			return nil
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return err
		}
		seen[key] = true
		rel := ""
		if r, err := filepath.Rel(pkgDir, abs); err == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
		snaps = append(snaps, updateFileSnapshot{path: abs, rel: rel, data: data, mode: info.Mode(), modTime: info.ModTime()})
		return nil
	}

	for _, p := range patterns {
		if root, ok := strings.CutSuffix(p, "/**"); ok {
			dir := filepath.Join(pkgDir, filepath.FromSlash(root))
			if _, err := os.Stat(dir); err != nil {
				continue
			}
			err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() {
					return nil
				}
				return add(p)
			})
			if err != nil {
				return nil, err
			}
			continue
		}
		matches, err := filepath.Glob(filepath.Join(pkgDir, filepath.FromSlash(p)))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			if err := add(m); err != nil {
				return nil, err
			}
		}
	}
	for _, p := range extra {
		if p == "" {
			continue
		}
		if err := add(p); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(snaps, func(a, b updateFileSnapshot) int { return strings.Compare(a.path, b.path) })
	return snaps, nil
}

// restoreUpdateFiles writes the snapshots back, keeping their original
// modification times.
func restoreUpdateFiles(snapshots []updateFileSnapshot) error {
	for _, s := range snapshots {
		if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
			return err
		}
		mode := s.mode.Perm()
		if mode == 0 {
			mode = 0o644
		}
		if err := os.WriteFile(s.path, s.data, mode); err != nil {
			return err
		}
		if !s.modTime.IsZero() {
			_ = os.Chtimes(s.path, s.modTime, s.modTime)
		}
	}
	return nil
}

// isSecretConfigFile reports files that must not be copied into the update
// record: anything in an ssl folder and common key and certificate files.
func isSecretConfigFile(rel string) bool {
	lower := strings.ToLower(rel)
	for _, seg := range strings.Split(lower, "/") {
		if seg == "ssl" || seg == "certs" || seg == "private" {
			return true
		}
	}
	switch path.Ext(lower) {
	case ".key", ".pem", ".crt", ".cer", ".pfx", ".p12":
		return true
	}
	return false
}

// writeUpdateRecord saves the user's configuration and the new version's
// defaults for comparison. zipPath may be empty when the package is not a
// zip; then only your-config is written.
func writeUpdateRecord(recordDir, name, fromVersion, toVersion string, snaps []updateFileSnapshot, zipPath, stripTop string, defaults []string) error {
	yours := filepath.Join(recordDir, updateRecordYours)
	newDefaults := filepath.Join(recordDir, updateRecordDefaults)
	if err := os.MkdirAll(recordDir, 0o755); err != nil {
		return err
	}

	kept := map[string][]byte{}
	var secrets int
	for _, s := range snaps {
		if s.rel == "" {
			continue
		}
		kept[strings.ToLower(s.rel)] = s.data
		if isSecretConfigFile(s.rel) {
			secrets++
			continue
		}
		dst := filepath.Join(yours, filepath.FromSlash(s.rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, s.data, 0o644); err != nil {
			return err
		}
	}

	var differs, added, same []string
	if zipPath != "" && len(defaults) > 0 {
		if err := packages.ExtractZipMatching(zipPath, newDefaults, stripTop, func(rel string) bool {
			return matchUpdatePattern(rel, defaults) && !isSecretConfigFile(rel)
		}); err != nil {
			return fmt.Errorf("saving the new defaults: %w", err)
		}
		_ = filepath.WalkDir(newDefaults, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			r, _ := filepath.Rel(newDefaults, p)
			rel := filepath.ToSlash(r)
			mine, ok := kept[strings.ToLower(rel)]
			switch {
			case !ok:
				added = append(added, rel)
			case bytes.Equal(normalizeEOL(mine), normalizeEOL(readFileOrNil(p))):
				same = append(same, rel)
			default:
				differs = append(differs, rel)
			}
			return nil
		})
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Xhin GoAmpp update of %s\r\n", name)
	fmt.Fprintf(&b, "From: %s\r\nTo:   %s\r\nDate: %s\r\n\r\n", fromVersion, toVersion, time.Now().Format("Mon 2 Jan 2006 15:04"))
	b.WriteString("Your configuration was kept: the files in " + updateRecordYours + "\\ were put back\r\n")
	b.WriteString("after the update. The clean files of the new version are in " + updateRecordDefaults + "\\,\r\n")
	b.WriteString("so you can compare them, for example with WinMerge or VS Code.\r\n")
	if secrets > 0 {
		fmt.Fprintf(&b, "\r\n%d certificate/key file(s) were kept in place but not copied here.\r\n", secrets)
	}
	writeList := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "\r\n%s (%d):\r\n", title, len(items))
		for _, it := range items {
			b.WriteString("  " + it + "\r\n")
		}
	}
	writeList("Defaults that differ from your files (your version is in use)", differs)
	writeList("New in this version (installed as shipped)", added)
	if len(same) > 0 {
		fmt.Fprintf(&b, "\r\n%d other file(s) are identical to the new defaults.\r\n", len(same))
	}
	return os.WriteFile(filepath.Join(recordDir, "README.txt"), []byte(b.String()), 0o644)
}

func normalizeEOL(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }

func readFileOrNil(p string) []byte {
	b, _ := os.ReadFile(p)
	return b
}

// updateRecordRoot is where update records are kept.
func updateRecordRoot(baseDir string) string { return filepath.Join(baseDir, "backups", "updates") }

// UpdateBackupFolder is the folder with every package's update records.
func UpdateBackupFolder() string { return updateRecordRoot(App.BaseDir) }

func newUpdateRecordDir(baseDir, name string, now time.Time) string {
	dir := filepath.Join(updateRecordRoot(baseDir), strings.ReplaceAll(name, " ", "-"), now.Format(backupRunLayout))
	for i := 1; ; i++ {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return dir
		}
		dir = filepath.Join(updateRecordRoot(baseDir), strings.ReplaceAll(name, " ", "-"), now.Add(time.Duration(i)*time.Second).Format(backupRunLayout))
	}
}
