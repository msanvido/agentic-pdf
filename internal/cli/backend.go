package cli

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/msanvido/agentic-pdf/internal/core"
)

//go:embed agentic.ppd
var agenticPPD string

//go:embed pdffilter.sh
var pdfFilterScript string

// DefaultReceiverPort is the localhost port the CUPS backend hands printed
// PDFs to; the user-space receiver (launchd agent) listens here.
const DefaultReceiverPort = 47631

// FallbackInboxDir is the world-writable fallback directory used when the
// localhost receiver is unreachable from the sandboxed CUPS backend.
const FallbackInboxDir = "/var/tmp/agentic-pdf-inbox"

func writeTempStaging(pattern string, content []byte, perm os.FileMode) (string, func(), error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", nil, err
	}
	name := f.Name()
	if _, err := f.Write(content); err != nil {
		f.Close()
		os.Remove(name)
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		os.Remove(name)
		return "", nil, err
	}
	_ = os.Chmod(name, perm)
	return name, func() { os.Remove(name) }, nil
}

// InstallBackend installs the CUPS virtual printer (macOS/Linux with CUPS).
// Architecture on macOS:
//
//	app --print--> cupsd (sandboxed) --> backend script
//	                                   | curl POST localhost:<port>
//	                                   v
//	receiver ("agentic-pdf receive", user LaunchAgent) --convert--> output dir
//
// Everything after the sandbox boundary runs as the logged-in user.
func InstallBackend(spool string) error {
	if spool == "" {
		spool = core.DefaultOutDir()
	}
	if err := os.MkdirAll(spool, 0o755); err != nil {
		return err
	}
	_ = os.MkdirAll(FallbackInboxDir, 0o777)
	_ = os.Chmod(FallbackInboxDir, 0o777)

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolving executable path: %w", err)
	}
	port := DefaultReceiverPort

	fmt.Fprintln(os.Stderr, "Installing CUPS backend (requires sudo)…")

	// 1. User-space receiver as a LaunchAgent, started immediately.
	if runtime.GOOS == "darwin" {
		if err := installReceiveAgent(exe, port, spool); err != nil {
			return err
		}
	}

	// 2. Backend + filter + queue (root-owned locations), staged via secure temp files.
	tmpScript, cleanScript, err := writeTempStaging("agentic-pdf-backend-*", []byte(buildBackendScript(port)), 0o755)
	if err != nil {
		return err
	}
	defer cleanScript()
	run("sudo", "cp", tmpScript, "/usr/libexec/cups/backend/agentpdf")
	run("sudo", "chown", "root:wheel", "/usr/libexec/cups/backend/agentpdf")
	run("sudo", "chmod", "755", "/usr/libexec/cups/backend/agentpdf")

	ppd, cleanPPD, err := writeTempStaging("agentic-pdf-*.ppd", []byte(agenticPPD), 0o644)
	if err != nil {
		return err
	}
	defer cleanPPD()

	pdff, cleanFilter, err := writeTempStaging("agentic-pdf-filter-*", []byte(pdfFilterScript), 0o755)
	if err != nil {
		return err
	}
	defer cleanFilter()
	run("sudo", "cp", pdff, "/usr/libexec/cups/filter/agentic_pdf")
	run("sudo", "chown", "root:wheel", "/usr/libexec/cups/filter/agentic_pdf")
	run("sudo", "chmod", "755", "/usr/libexec/cups/filter/agentic_pdf")
	run("sudo", "lpadmin", "-p", "AgenticPDF",
		"-v", fmt.Sprintf("agentpdf://127.0.0.1:%d", port),
		"-P", ppd,
		"-D", "Agentic PDF Printer")
	// A single backend failure must not stop the queue.
	run("sudo", "lpadmin", "-p", "AgenticPDF",
		"-o", "printer-error-policy=retry-current-job")
	run("sudo", "lpadmin", "-p", "AgenticPDF", "-E")
	run("sudo", "cupsenable", "AgenticPDF")
	run("sudo", "launchctl", "kickstart", "-k", "system/org.cups.cupsd")

	fmt.Printf(`✅ Installed "Agentic PDF Printer".
   - Queue:   AgenticPDF (available in every Print dialog)
   - Output:  %s
   - Receiver: user LaunchAgent on 127.0.0.1:%d
Print from any app and pick "Agentic PDF Printer" — the resulting PDF lands
in the output folder with an embedded agent-readable layer.
`, spool, port)
	return nil
}

func installReceiveAgent(exe string, port int, spool string) error {
	plist := receivePlistPath()
	content := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key><string>%s</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>receive</string>
        <string>--port</string>
        <string>%d</string>
        <string>--out</string>
        <string>%s</string>
    </array>
    <key>RunAtLoad</key><true/>
    <key>KeepAlive</key><true/>
    <key>StandardErrorPath</key><string>%s/.receive.log</string>
</dict>
</plist>
`, receiveLabel, exe, port, spool, spool)
	tmpPlist, cleanPlist, err := writeTempStaging("agentic-pdf-receive-*.plist", []byte(content), 0o644)
	if err != nil {
		return err
	}
	defer cleanPlist()

	owner := os.Getenv("SUDO_USER")
	if owner == "" || owner == "root" {
		owner = os.Getenv("USER")
	}
	if owner != "" {
		run("sudo", "cp", tmpPlist, plist)
		run("sudo", "chown", owner, plist)
	} else if err := os.WriteFile(plist, []byte(content), 0o644); err != nil {
		return err
	}
	tryRun("launchctl", "unload", plist)
	// CRITICAL: load into the invoking user's gui domain. Running plain
	// `launchctl load` under sudo registers the agent in the ROOT domain,
	// spawning a root-owned receiver that races the user's instance.
	if u := os.Getenv("SUDO_USER"); u != "" && u != "root" {
		run("sudo", "-u", u, "launchctl", "load", plist)
	} else {
		if err := exec.Command("launchctl", "load", plist).Run(); err != nil {
			return fmt.Errorf("loading receiver LaunchAgent: %w", err)
		}
	}
	return nil
}

const receiveLabel = "com.agentic-pdf.receive"

func receivePlistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", receiveLabel+".plist")
}

func UninstallBackend() error {
	fmt.Fprintln(os.Stderr, "Removing CUPS backend (requires sudo)…")
	tryRun("sudo", "lpadmin", "-x", "AgenticPDF")
	run("sudo", "rm", "-f", "/usr/libexec/cups/backend/agentpdf")
	run("sudo", "rm", "-f", "/usr/libexec/cups/filter/agentic_pdf")
	if runtime.GOOS == "darwin" {
		plist := receivePlistPath()
		if u := os.Getenv("SUDO_USER"); u != "" && u != "root" {
			tryRun("sudo", "-u", u, "launchctl", "unload", plist)
		} else {
			tryRun("launchctl", "unload", plist)
		}
		tryRun("sudo", "rm", "-f", plist)
		run("sudo", "launchctl", "kickstart", "-k", "system/org.cups.cupsd")
	}
	fmt.Println("✅ Uninstalled.")
	return nil
}

func buildBackendScript(port int) string {
	return `#!/bin/sh
# CUPS backend for agentic-pdf.
#
# The cupsd sandbox denies arbitrary filesystem writes, so we buffer the job
# payload safely first (supporting both $6 file argument and stdin), then POST
# it to the user-space receiver over localhost. If the receiver is unreachable,
# we move the buffered PDF into ` + FallbackInboxDir + ` for pickup.

# Discovery (no args): advertise the device.
if [ $# -eq 0 ]; then
  echo 'network agentpdf "Agentic PDF Printer" "Prints to agentic PDFs with an embedded agent-readable layer"'
  exit 0
fi

job_id="$1"; user="$2"; title="$3"; copies="$4"; options="$5"; file="$6"

say() {
  echo "agentpdf: $*" >&2          # -> /var/log/cups/error_log
  logger -t agentpdf "$*" 2>/dev/null
}

# Buffer job data once so fallback still has the full payload if curl fails.
spool_tmp=$(mktemp /var/tmp/agentpdf.spool.XXXXXX 2>/dev/null || mktemp /tmp/agentpdf.spool.XXXXXX)
if [ -z "$spool_tmp" ]; then
  say "job $job_id: could not create temp spool file"
  exit 1
fi
trap 'rm -f "$spool_tmp"' EXIT

if [ -n "$file" ] && [ -r "$file" ]; then
  cp "$file" "$spool_tmp" || { say "job $job_id: failed reading $file"; exit 1; }
else
  cat > "$spool_tmp" || { say "job $job_id: failed reading stdin"; exit 1; }
fi

# Primary: POST to the receiver.
rc=$(curl -s --max-time 120 \
      -H "X-Job-Id: $job_id" \
      -H "X-Job-Title: $title" \
      --data-binary "@$spool_tmp" \
      -o /dev/null -w "%{http_code}" \
      "http://127.0.0.1:` + strconv.Itoa(port) + `/print")
if [ "$rc" = "200" ]; then
  say "job $job_id: delivered via receiver"
  echo "READY"
  exit 0
fi
say "job $job_id: receiver unreachable (HTTP $rc) - dropping to fallback inbox"

# Fallback: move buffered PDF into the shared fallback inbox.
mkdir -p "` + FallbackInboxDir + `" 2>/dev/null
safe_title=$(printf '%s' "$title" | tr -c 'A-Za-z0-9 _-' '_' | cut -c1-80)
[ -z "$safe_title" ] && safe_title="Untitled"
fallback=$(mktemp "` + FallbackInboxDir + `/agentpdf.${job_id}.${safe_title}.XXXXXX.pdf" 2>/dev/null)
if [ -z "$fallback" ]; then
  fallback="/tmp/agentpdf.${job_id}.${safe_title}.$$.pdf"
fi
cp "$spool_tmp" "$fallback" 2>/dev/null || { say "job $job_id: fallback write failed"; exit 1; }
chmod 666 "$fallback" 2>/dev/null
say "job $job_id: dropped $fallback"

echo "READY"
exit 0
`
}

func run(name string, args ...string) {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		die(fmt.Sprintf("%s failed: %v", name, err))
	}
}

func tryRun(name string, args ...string) {
	_ = exec.Command(name, args...).Run()
}

func die(msg string) {
	fmt.Fprintf(os.Stderr, "error: %s\n", msg)
	os.Exit(1)
}

// OpenBrowser opens url in the default browser.
func OpenBrowser(url string) {
	switch runtime.GOOS {
	case "darwin":
		tryRun("open", url)
	case "windows":
		tryRun("cmd", "/c", "start", strings.ReplaceAll(url, "&", "^&"))
	default:
		tryRun("xdg-open", url)
	}
}
