//go:build windows

package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"goampp/internal/config"
	"goampp/internal/packages"
	"goampp/internal/pathenv"
)

func AvailableServiceUpdates() []packages.ServiceUpdateInfo {
	packages.UpdateStateMu.RLock()
	defer packages.UpdateStateMu.RUnlock()

	out := make([]packages.ServiceUpdateInfo, 0)
	for _, ms := range App.Services {
		info, ok := packages.ServiceUpdates[ms.Conf.Name]
		if !ok || !info.Installed || !info.Available || info.Err != nil {
			continue
		}
		out = append(out, info)
	}
	return out
}

func ApplyServiceUpdates(names []string) {
	if !packages.UpdateOperationMu.TryLock() {
		App.AppendLog("updates: another package operation is already in progress")
		uiUpdateApplyDone()
		return
	}
	defer packages.UpdateOperationMu.Unlock()

	updated := 0
	failed := 0
	for _, name := range names {
		if err := applyServiceUpdate(name); err != nil {
			failed++
			App.AppendLog(fmt.Sprintf("updates: %s: %v", name, err))
			continue
		}
		updated++
	}

	uiUpdateApplyDone()
	switch {
	case failed > 0 && updated > 0:
		SetStatus(fmt.Sprintf("Updated %d package(s), %d failed", updated, failed))
	case failed > 0:
		SetStatus(fmt.Sprintf("Update failed for %d package(s)", failed))
	default:
		SetStatus(fmt.Sprintf("Updated %d package(s)", updated))
	}
}

func applyServiceUpdate(name string) error {
	ms := App.findService(name)
	if ms == nil {
		return fmt.Errorf("service is no longer configured")
	}

	info, ok := packages.CachedServiceUpdate(name)
	if !ok || !info.Installed || !info.Available || info.Err != nil {
		return fmt.Errorf("no resolved update is available")
	}
	if info.Latest.URL == "" || info.Latest.FileName == "" {
		return fmt.Errorf("resolved update package is incomplete")
	}

	stopped, err := stopServicesForPackageUpdate(ms)
	if err != nil {
		restartServicesAfterPackageUpdate(stopped)
		return err
	}
	defer restartServicesAfterPackageUpdate(stopped)

	variant := ""
	if spec, ok := packages.DownloadCatalog[name]; ok && len(spec.Variants) > 0 {
		variant = packages.EffectiveVariant(name, ms.Conf.ActiveVersion)
	}

	preserve := preservedUpdateFiles(ms)
	App.AppendLog(fmt.Sprintf("[%s] updating %s → %s", name,
		CompactServiceVersion(name, info.Current.Version),
		CompactServiceVersion(name, info.Latest.Version)))
	if err := updatePackageFromResolution(name, variant, App.BaseDir, info.Current.Version, info.Latest, preserve, App.AppendLog, uiDownloadProgress); err != nil {
		return err
	}

	if err := packages.WriteInstalledPackage(App.BaseDir, name, variant, info.Latest); err != nil {
		return fmt.Errorf("record installed package: %w", err)
	}
	markServiceUpdated(name, variant, info.Latest)
	return nil
}

func markServiceUpdated(name, variant string, latest packages.DownloadResolution) {
	now := time.Now()
	meta := packages.InstalledPackage{
		Name:        name,
		Variant:     variant,
		Version:     latest.Version,
		PackageID:   latest.PackageID,
		FileName:    latest.FileName,
		URL:         latest.URL,
		InstalledAt: now,
	}

	packages.UpdateStateMu.Lock()
	packages.ServiceUpdates[name] = packages.ServiceUpdateInfo{
		Name:      name,
		Installed: true,
		Current:   meta,
		Latest:    latest,
		Available: false,
	}
	packages.UpdateStateMu.Unlock()
}

func stopServicesForPackageUpdate(ms *ManagedService) ([]*ManagedService, error) {
	candidates := []*ManagedService{ms}
	if ms.Conf.Name == "Erlang" {
		if rabbit := App.findService("RabbitMQ"); rabbit != nil {
			candidates = append(candidates, rabbit)
		}
	}

	stopped := make([]*ManagedService, 0, len(candidates))
	seen := map[*ManagedService]bool{}
	for _, candidate := range candidates {
		if candidate == nil || candidate.Service == nil || seen[candidate] || !candidate.Service.Running() {
			continue
		}
		seen[candidate] = true
		App.AppendLog(fmt.Sprintf("[%s] stopping for package update", candidate.Conf.Name))
		if err := candidate.Service.Stop(); err != nil {
			return stopped, fmt.Errorf("stop %s: %w", candidate.Conf.Name, err)
		}
		stopped = append(stopped, candidate)
	}

	deadline := time.Now().Add(10 * time.Second)
	for _, candidate := range stopped {
		for candidate.Service.Running() && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
		if candidate.Service.Running() {
			return stopped, fmt.Errorf("%s did not stop in time", candidate.Conf.Name)
		}
	}
	return stopped, nil
}

func restartServicesAfterPackageUpdate(services []*ManagedService) {
	for i := len(services) - 1; i >= 0; i-- {
		ms := services[i]
		if ms == nil || ms.Service == nil || ms.Service.Running() {
			continue
		}
		if err := ms.Service.Start(); err != nil {
			App.AppendLog(fmt.Sprintf("[%s] restart after update: %v", ms.Conf.Name, err))
		} else {
			App.AppendLog(fmt.Sprintf("[%s] restarted after update", ms.Conf.Name))
		}
	}
}

func preservedUpdateFiles(ms *ManagedService) []string {
	var paths []string
	if ms != nil && ms.Conf.ConfigFile != "" {
		paths = append(paths, config.ExpandPath(ms.Conf.ConfigFile, App.BaseDir))
	}
	if ms != nil && ms.Conf.Name == "phpMyAdmin" {
		paths = append(paths, filepath.Join(App.BaseDir, "www", "phpmyadmin", "config.inc.php"))
	}
	return paths
}

func updatePackageFromResolution(name, variant, baseDir, fromVersion string, resolved packages.DownloadResolution, preserve []string, log func(string), progress packages.ProgressFunc) error {
	spec, ok := packages.DownloadCatalog[name]
	if !ok {
		return fmt.Errorf("no download info registered for %q", name)
	}
	if resolved.URL == "" || resolved.FileName == "" {
		return fmt.Errorf("[%s] resolved package is incomplete", name)
	}
	if progress == nil {
		progress = packages.NopProgress
	}

	notes := spec.Notes
	if len(spec.Variants) > 0 && variant != "" {
		found := false
		for _, v := range spec.Variants {
			if v.Version != variant {
				continue
			}
			found = true
			if v.Notes != "" {
				notes = v.Notes
			}
			break
		}
		if !found {
			return fmt.Errorf("[%s] version %q not in catalogue", name, variant)
		}
	}

	packages.DownloadMu.Lock()
	defer packages.DownloadMu.Unlock()

	canonicalDir := filepath.Join(baseDir, filepath.FromSlash(spec.InstallDir))
	installDir := canonicalDir
	if len(spec.Variants) > 0 && variant != "" {
		installDir = canonicalDir + "-" + variant
	}

	set := updatePreserveSets[name]
	snapshots, err := snapshotPackageConfig(canonicalDir, set.preserve, preserve, log)
	if err != nil {
		return fmt.Errorf("preserve configuration: %w", err)
	}
	if len(snapshots) > 0 {
		log(fmt.Sprintf("[%s] keeping your configuration: %d file(s)", name, len(snapshots)))
	}
	restored := false
	defer func() {
		if restored || len(snapshots) == 0 {
			return
		}
		if err := restoreUpdateFiles(snapshots); err != nil {
			log(fmt.Sprintf("[%s] configuration restore after failed update: %v", name, err))
		}
	}()

	progress("starting", name, 0, 0)
	log(fmt.Sprintf("[%s] %s — starting update", name, resolved.Version))
	if notes != "" {
		log("  note: " + notes)
	}

	dlDir := filepath.Join(baseDir, "downloads")
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		progress("idle", name, 0, 0)
		return fmt.Errorf("create downloads dir: %w", err)
	}
	dlPath := filepath.Join(dlDir, resolved.FileName)
	// Updates always re-download the resolved package. This matters for stable
	// URLs such as MinIO and Composer whose filename does not change per release.
	if err := packages.HttpDownload(resolved.URL, dlPath, log, func(done, total int64) {
		progress("downloading", name, done, total)
	}); err != nil {
		progress("idle", name, 0, 0)
		return fmt.Errorf("download: %w", err)
	}

	if len(snapshots) > 0 || len(set.defaults) > 0 {
		zipPath := ""
		if spec.Kind == "zip" {
			zipPath = dlPath
		}
		recordDir := newUpdateRecordDir(baseDir, name, time.Now())
		if err := writeUpdateRecord(recordDir, name, fromVersion, resolved.Version, snapshots, zipPath, resolved.StripTop, set.defaults); err != nil {
			log(fmt.Sprintf("[%s] saving the update record failed (your configuration is still kept): %v", name, err))
		} else {
			log(fmt.Sprintf("[%s] previous configuration and new defaults saved in %s", name, recordDir))
		}
	}

	if err := packages.EnsureInstallDir(installDir); err != nil {
		progress("idle", name, 0, 0)
		return fmt.Errorf("create install dir: %w", err)
	}

	switch spec.Kind {
	case "zip":
		log(fmt.Sprintf("  extracting update into %s", installDir))
		progress("extracting", name, 0, 0)
		if err := packages.ExtractZip(dlPath, installDir, resolved.StripTop, func(done, total int64) {
			progress("extracting", name, done, total)
		}); err != nil {
			progress("idle", name, 0, 0)
			return fmt.Errorf("extract: %w", err)
		}
	case "file":
		target := spec.TargetFile
		if target == "" {
			target = resolved.FileName
		}
		log(fmt.Sprintf("  replacing %s/%s", installDir, target))
		if err := packages.CopyFile(dlPath, filepath.Join(installDir, target)); err != nil {
			progress("idle", name, 0, 0)
			return fmt.Errorf("copy: %w", err)
		}
	case "exe":
		log(fmt.Sprintf("  running silent updater → %s (this may take 30–60s)", installDir))
		progress("post-install", name, 0, 0)
		absInstallDir, _ := filepath.Abs(installDir)
		cmd := exec.Command(dlPath, "/S", "/D="+absInstallDir)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		if out, err := cmd.CombinedOutput(); err != nil {
			log("  installer output: " + strings.TrimSpace(string(out)))
			progress("idle", name, 0, 0)
			return fmt.Errorf("silent installer: %w", err)
		}
	default:
		progress("idle", name, 0, 0)
		return fmt.Errorf("unknown kind: %q", spec.Kind)
	}

	if installDir != canonicalDir {
		if err := mergeVariantUpdate(canonicalDir, installDir, log); err != nil {
			progress("idle", name, 0, 0)
			return err
		}
	}

	// The post-install step prepares the new version's files; the user's
	// configuration goes back on top afterwards, so it cannot rewrite
	// settings such as DocumentRoot, ServerName or display_errors.
	if spec.PostInstall != nil {
		progress("post-install", name, 0, 0)
		if err := spec.PostInstall(canonicalDir, log); err != nil {
			progress("idle", name, 0, 0)
			return fmt.Errorf("post-install: %w", err)
		}
	}

	if err := restoreUpdateFiles(snapshots); err != nil {
		progress("idle", name, 0, 0)
		return fmt.Errorf("restore configuration: %w", err)
	}
	restored = true
	if len(snapshots) > 0 {
		log(fmt.Sprintf("[%s] your configuration was put back (%d file(s))", name, len(snapshots)))
	}

	if spec.CheckFile != "" {
		if _, err := os.Stat(filepath.Join(canonicalDir, filepath.FromSlash(spec.CheckFile))); err != nil {
			progress("idle", name, 0, 0)
			return fmt.Errorf("updated package validation: %w", err)
		}
	}

	log(fmt.Sprintf("[%s] update complete", name))
	if n, err := pathenv.AddGoamppToUserPath(); err != nil {
		log(fmt.Sprintf("[%s] PATH update skipped: %v", name, err))
	} else if n > 0 {
		log(fmt.Sprintf("[%s] added %d bin dir(s) to user PATH — open a new terminal to use them", name, n))
	}

	progress("done", name, 0, 0)
	time.Sleep(500 * time.Millisecond)
	progress("idle", name, 0, 0)
	return nil
}

// mergeVariantUpdate refreshes the active branch without mirroring/deleting
// files that users installed into the canonical runtime directory (npm globals,
// pip packages, php.ini, and similar local state).
func mergeVariantUpdate(canonical, target string, log func(string)) error {
	if fi, err := os.Lstat(canonical); err == nil {
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			if err := os.Remove(canonical); err != nil {
				return fmt.Errorf("remove old junction: %w", err)
			}
		}
	}
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		return fmt.Errorf("create canonical dir: %w", err)
	}

	cmd := exec.Command("robocopy", target, canonical,
		"/E", "/NJH", "/NJS", "/NFL", "/NDL", "/NP", "/R:1", "/W:1")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code := exitErr.ExitCode()
			if code >= 0 && code < 8 {
				err = nil
			}
		}
	}
	if err != nil {
		return fmt.Errorf("robocopy update %s → %s: %v: %s",
			target, canonical, err, strings.TrimSpace(string(out)))
	}
	log(fmt.Sprintf("  refreshed active version from %s (preserved local extras)", filepath.Base(target)))
	return nil
}
