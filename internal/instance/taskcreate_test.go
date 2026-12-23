//go:build windows

package instance

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeFolderAndQuote(t *testing.T) {
	for in, want := range map[string]string{"": `\`, `\`: `\`, "Portal_2027": `\Portal_2027\`, `\Portal_2027\`: `\Portal_2027\`, "a/b": `\a\b\`} {
		if got := NormalizeFolder(in); got != want {
			t.Errorf("NormalizeFolder(%q) = %q, want %q", in, got, want)
		}
	}
	if got := psQuote("it's"); got != "'it''s'" {
		t.Errorf("psQuote = %s", got)
	}
	s := createTaskScript(TaskOptions{Folder: `\P\`, Name: "X (bg)", User: `AD\o'neil`, Highest: true,
		Replace: &TaskInfo{Path: `\`, Name: "Old"}}, `C:\x\xhingoampp.exe`, `C:\x\logs\r.json`)
	for _, want := range []string{`-UserName 'AD\o''neil'`, `-RunLevel Highest`, `-TaskPath '\P\' -TaskName 'X (bg)'`,
		`Unregister-ScheduledTask -TaskPath '\' -TaskName 'Old'`, `-WorkingDirectory 'C:\x'`} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %s:\n%s", want, s)
		}
	}
	s = createTaskScript(TaskOptions{Folder: `\P\`, Name: "X", Replace: &TaskInfo{Path: `\p\`, Name: "x"}}, `C:\x.exe`, `r`)
	if strings.Contains(s, "Unregister") || !strings.Contains(s, "-RunLevel Limited") {
		t.Errorf("same task must not be removed:\n%s", s)
	}
}

// TestCreateTaskInteractive drives the whole flow on a CI runner (no UAC
// there): the password prompt is answered with SendKeys. It needs
// XHIN_TEST_TASK_USER and XHIN_TEST_TASK_PASS (a local account) and
// XHIN_TEST_EXE.
func TestCreateTaskInteractive(t *testing.T) {
	user, pass, exe := os.Getenv("XHIN_TEST_TASK_USER"), os.Getenv("XHIN_TEST_TASK_PASS"), os.Getenv("XHIN_TEST_EXE")
	if user == "" || exe == "" {
		t.Skip("XHIN_TEST_TASK_USER / XHIN_TEST_EXE not set")
	}
	go func() {
		// Wait for the credential prompt, screenshot it, type the password.
		ps := "Start-Sleep 8\n" + `Add-Type -AssemblyName System.Windows.Forms, System.Drawing, UIAutomationClient, UIAutomationTypes
$b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
[System.Drawing.Graphics]::FromImage($bmp).CopyFromScreen(0, 0, 0, 0, $bmp.Size)
$bmp.Save($env:XHIN_SHOT)
$A = [System.Windows.Automation.AutomationElement]
$wins = $A::RootElement.FindAll([System.Windows.Automation.TreeScope]::Children, [System.Windows.Automation.Condition]::TrueCondition)
foreach ($w in $wins) { 'window: ' + $w.Current.Name + ' [' + $w.Current.ClassName + ']' }
$cond = New-Object System.Windows.Automation.PropertyCondition($A::IsPasswordProperty, $true)
$pw = $null
foreach ($w in $wins) { if (-not $pw) { $pw = $w.FindFirst([System.Windows.Automation.TreeScope]::Descendants, $cond); if ($pw) { 'dialog: ' + $w.Current.Name } } }
if (-not $pw) { 'no password field found'; exit }
$pw.SetFocus()
Start-Sleep -Milliseconds 500
[System.Windows.Forms.SendKeys]::SendWait($env:XHIN_TEST_TASK_PASS + '{ENTER}')
'password typed'`
		c := exec.Command("powershell.exe", "-NoProfile", "-Command", ps)
		c.Env = append(os.Environ(), "XHIN_SHOT="+filepath.Join(os.Getenv("RUNNER_TEMP"), "credential-prompt.png"))
		out, err := c.CombinedOutput()
		t.Logf("prompt helper: %v %s", err, out)
	}()
	_ = pass
	start := time.Now()
	got, err := CreateBackgroundTask(TaskOptions{Folder: "Portal_2027", Name: "Xhin GoAmpp (background)", User: user, Highest: true}, exe)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Logf("task created for %s in %s", got, time.Since(start).Round(time.Second))
	tasks, err := FindBackgroundTasks(exe)
	if err != nil || len(tasks) != 1 || tasks[0].Full() != `\Portal_2027\Xhin GoAmpp (background)` || !tasks[0].Highest || tasks[0].Args != "--background" {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	t.Logf("found: %+v", tasks[0])
	if err := RemoveBackgroundTask(tasks[0], exe); err != nil {
		t.Fatal(err)
	}
	if tasks, _ := FindBackgroundTasks(exe); len(tasks) != 0 {
		t.Fatalf("still there: %+v", tasks)
	}
}
