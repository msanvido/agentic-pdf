package cli

import (
	"os"
	"os/exec"
	"runtime"
)

// notifyUser shows a desktop notification when an agentic PDF is ready.
// Arguments are passed out-of-band (never interpolated into shell/script code)
// so untrusted PDF titles cannot inject commands. Best-effort: failures ignored.
func notifyUser(title, message string) {
	switch runtime.GOOS {
	case "darwin":
		cmd := exec.Command("osascript",
			"-e", "on run argv",
			"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
			"-e", "end run",
			"--", title, message,
		)
		_ = cmd.Start()
	case "windows":
		const script = `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null; ` +
			`$t = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02); ` +
			`$t.GetElementsByTagName("text").Item(0).AppendChild($t.CreateTextNode($env:AGENTIC_NOTIFY_TITLE)) | Out-Null; ` +
			`$t.GetElementsByTagName("text").Item(1).AppendChild($t.CreateTextNode($env:AGENTIC_NOTIFY_MSG)) | Out-Null; ` +
			`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier("agentic-pdf").Show([Windows.UI.Notifications.ToastNotification]::new($t))`
		cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
		cmd.Env = append(os.Environ(),
			"AGENTIC_NOTIFY_TITLE="+title,
			"AGENTIC_NOTIFY_MSG="+message,
		)
		_ = cmd.Start()
	default:
		if p, err := exec.LookPath("notify-send"); err == nil {
			_ = exec.Command(p, "--", title, message).Start()
		}
	}
}
