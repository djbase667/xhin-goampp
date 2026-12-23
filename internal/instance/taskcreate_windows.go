//go:build windows

package instance

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TaskInfo describes a Task Scheduler task that runs Xhin GoAmpp.
type TaskInfo struct {
	Path    string `json:"path"` // folder, e.g. \Portal_2027\
	Name    string `json:"name"`
	User    string `json:"user"`
	State   string `json:"state"`
	Highest bool   `json:"highest"`
	Args    string `json:"args"`
}

// Full is the folder and name together, as Task Scheduler shows it.
func (t TaskInfo) Full() string { return t.Path + t.Name }

// TaskOptions are the choices for a new startup task.
type TaskOptions struct {
	Folder  string // \ or \Portal_2027\
	Name    string
	User    string // pre-filled in the password prompt
	Highest bool
	// Replace is the task being replaced; it is removed when the new one
	// has another folder or name.
	Replace *TaskInfo
}

// ErrUACDeclined means the administrator confirmation was declined.
var ErrUACDeclined = errors.New("the administrator confirmation (UAC) was declined; nothing was changed")

// ErrCancelled means the password prompt was cancelled.
var ErrCancelled = errors.New("cancelled; nothing was changed")

// FindBackgroundTasks lists the tasks whose action runs exePath.
func FindBackgroundTasks(exePath string) ([]TaskInfo, error) {
	script := psModulePrefix + `$exe = $env:XHIN_EXE
$out = @(Get-ScheduledTask | Where-Object {
  $_.Actions | Where-Object { $_.Execute -and ($_.Execute.Trim('"') -ieq $exe) }
} | ForEach-Object {
  $a = @($_.Actions | Where-Object { $_.Execute -and ($_.Execute.Trim('"') -ieq $exe) })[0]
  [pscustomobject]@{ path = $_.TaskPath; name = $_.TaskName; user = [string]$_.Principal.UserId;
    state = [string]$_.State; highest = ([string]$_.Principal.RunLevel -eq 'Highest'); args = [string]$a.Arguments }
})
ConvertTo-Json -InputObject $out -Compress`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.Env = append(cmd.Environ(), "XHIN_EXE="+exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("reading Task Scheduler: %v", err)
	}
	var tasks []TaskInfo
	text := strings.TrimSpace(string(out))
	if text == "" || text == "null" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(text), &tasks); err != nil {
		return nil, fmt.Errorf("reading Task Scheduler: %v", err)
	}
	return tasks, nil
}

// NormalizeFolder turns "Portal_2027" or "\Portal_2027" into "\Portal_2027\".
func NormalizeFolder(f string) string {
	f = strings.Trim(strings.TrimSpace(strings.ReplaceAll(f, "/", `\`)), `\`)
	if f == "" {
		return `\`
	}
	return `\` + f + `\`
}

// psModulePrefix makes Windows PowerShell load its own modules even when
// started from PowerShell 7, whose module path it would otherwise inherit.
const psModulePrefix = "$env:PSModulePath = \"$env:ProgramFiles\\WindowsPowerShell\\Modules;$env:SystemRoot\\system32\\WindowsPowerShell\\v1.0\\Modules\"\n"

// psQuote makes a PowerShell single-quoted string.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// createTaskScript is run elevated. It asks for the account's password in
// Windows' own credential prompt, so Xhin GoAmpp never sees it, registers
// the task and starts it, then writes the outcome to resultFile.
func createTaskScript(o TaskOptions, exePath, resultFile string) string {
	runLevel := "Limited"
	if o.Highest {
		runLevel = "Highest"
	}
	remove := ""
	if r := o.Replace; r != nil && !(strings.EqualFold(r.Path, o.Folder) && strings.EqualFold(r.Name, o.Name)) {
		remove = fmt.Sprintf("Unregister-ScheduledTask -TaskPath %s -TaskName %s -Confirm:$false -ErrorAction SilentlyContinue\n  ",
			psQuote(r.Path), psQuote(r.Name))
	}
	return psModulePrefix + fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$result = %[1]s
function Done($ok, $msg) {
  ConvertTo-Json -InputObject @{ ok = $ok; message = [string]$msg } -Compress | Set-Content -LiteralPath $result -Encoding UTF8
  exit
}
try {
  $cred = Get-Credential -UserName %[2]s -Message 'Xhin GoAmpp: the password of the account that runs Xhin GoAmpp without signing in. Windows stores it with the task.'
  if (-not $cred) { Done $false 'cancelled' }
  $user = $cred.UserName.TrimStart('\')
  $a = New-ScheduledTaskAction -Execute %[3]s -Argument '--background' -WorkingDirectory %[4]s
  $t = New-ScheduledTaskTrigger -AtStartup
  $s = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
  Register-ScheduledTask -TaskPath %[5]s -TaskName %[6]s -Action $a -Trigger $t -Settings $s -User $user -Password $cred.GetNetworkCredential().Password -RunLevel %[7]s -Description 'Runs Xhin GoAmpp in the background, without a window, from Windows startup.' -Force | Out-Null
  %[8]sStart-ScheduledTask -TaskPath %[5]s -TaskName %[6]s
  Done $true $user
} catch {
  Done $false $_.Exception.Message
}`, psQuote(resultFile), psQuote(o.User), psQuote(exePath), psQuote(filepath.Dir(exePath)),
		psQuote(o.Folder), psQuote(o.Name), runLevel, remove)
}

func removeTaskScript(t TaskInfo, resultFile string) string {
	return psModulePrefix + fmt.Sprintf(`$ErrorActionPreference = 'Stop'
try {
  Unregister-ScheduledTask -TaskPath %s -TaskName %s -Confirm:$false
  $r = @{ ok = $true; message = '' }
} catch { $r = @{ ok = $false; message = [string]$_.Exception.Message } }
ConvertTo-Json -InputObject $r -Compress | Set-Content -LiteralPath %s -Encoding UTF8`,
		psQuote(t.Path), psQuote(t.Name), psQuote(resultFile))
}

// CreateBackgroundTask registers the startup task. Windows asks for
// administrator confirmation (UAC) and then for the account's password.
// It returns the account the task runs as.
func CreateBackgroundTask(o TaskOptions, exePath string) (string, error) {
	o.Folder = NormalizeFolder(o.Folder)
	o.Name = strings.TrimSpace(o.Name)
	if o.Name == "" || strings.ContainsAny(o.Name, `\/:*?"<>|`) {
		return "", fmt.Errorf("the task name may not be empty or contain \\ / : * ? \" < > |")
	}
	return runElevatedScript(exePath, func(res string) string { return createTaskScript(o, exePath, res) })
}

// RemoveBackgroundTask removes a startup task (with UAC).
func RemoveBackgroundTask(t TaskInfo, exePath string) error {
	_, err := runElevatedScript(exePath, func(res string) string { return removeTaskScript(t, res) })
	return err
}

func runElevatedScript(exePath string, build func(resultFile string) string) (string, error) {
	dir := filepath.Join(filepath.Dir(exePath), "logs")
	_ = os.MkdirAll(dir, 0o755)
	res := filepath.Join(dir, fmt.Sprintf("task-%d.json", time.Now().UnixNano()))
	defer os.Remove(res)

	args := "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -EncodedCommand " + encodePS(build(res))
	if err := shellExecuteWait("runas", "powershell.exe", args, 10*time.Minute); err != nil {
		return "", err
	}
	data, err := os.ReadFile(res)
	if err != nil {
		return "", fmt.Errorf("Task Scheduler gave no answer")
	}
	var r struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(data), "\ufeff")), &r); err != nil {
		return "", fmt.Errorf("Task Scheduler: %s", strings.TrimSpace(string(data)))
	}
	if !r.OK {
		if r.Message == "cancelled" {
			return "", ErrCancelled
		}
		return "", errors.New(strings.TrimSpace(r.Message))
	}
	return r.Message, nil
}

// encodePS gives the base64 UTF-16LE form -EncodedCommand expects.
func encodePS(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     windows.Handle
}

var procShellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// shellExecuteWait starts a program with ShellExecuteEx (verb "runas"
// shows the UAC prompt) and waits for it to exit.
func shellExecuteWait(verb, file, args string, timeout time.Duration) error {
	const seeMaskNoCloseProcess, seeMaskNoAsync = 0x40, 0x100
	info := shellExecuteInfo{fMask: seeMaskNoCloseProcess | seeMaskNoAsync, nShow: windows.SW_HIDE}
	info.cbSize = uint32(unsafe.Sizeof(info))
	info.lpVerb, _ = windows.UTF16PtrFromString(verb)
	info.lpFile, _ = windows.UTF16PtrFromString(file)
	info.lpParameters, _ = windows.UTF16PtrFromString(args)
	r, _, err := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		if errors.Is(err, windows.Errno(1223)) { // ERROR_CANCELLED
			return ErrUACDeclined
		}
		return fmt.Errorf("starting PowerShell: %v", err)
	}
	if info.hProcess == 0 {
		return nil
	}
	defer windows.CloseHandle(info.hProcess)
	ev, err := windows.WaitForSingleObject(info.hProcess, uint32(timeout/time.Millisecond))
	if err != nil {
		return err
	}
	if ev != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("no answer within %s", timeout)
	}
	return nil
}
