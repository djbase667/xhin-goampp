//go:build windows

package instance

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
)

// StartBackgroundTask starts the Task Scheduler task(s) that run exePath,
// so the background instance takes over again after a window quits. Tasks
// are matched on their action's program, not their name, so it works
// whatever the task is called.
func StartBackgroundTask(exePath string, log func(string)) error {
	script := psModulePrefix + `$exe = $env:XHIN_EXE
$tasks = @(Get-ScheduledTask | Where-Object {
  $_.State -ne 'Disabled' -and ($_.Actions | Where-Object { $_.Execute -and ($_.Execute.Trim('"') -ieq $exe) })
})
foreach ($t in $tasks) { Start-ScheduledTask -InputObject $t; Write-Output ($t.TaskPath + $t.TaskName) }`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.Env = append(cmd.Environ(), "XHIN_EXE="+exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return fmt.Errorf("starting the scheduled task failed: %v %s", err, text)
	}
	if text == "" {
		log("no scheduled task runs " + exePath + "; the background instance starts again at the next Windows start")
		return nil
	}
	log("started scheduled task " + strings.ReplaceAll(text, "\r\n", ", "))
	return nil
}
