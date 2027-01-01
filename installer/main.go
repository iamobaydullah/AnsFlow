// AnsFlow Setup / Uninstaller (single file, per-user, no admin needed).
// Installs to %APPDATA%\AnsFlow, registers a Control Panel uninstall entry.
// Uninstall stops the app and deletes the whole folder, settings and startup entry.
package main

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

//go:embed app.exe
var appBytes []byte

const version = "0.1.3"

var (
	user32        = syscall.NewLazyDLL("user32.dll")
	pMessageBoxW  = user32.NewProc("MessageBoxW")
)

func u16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func msgBox(text, title string, flags uintptr) uintptr {
	r, _, _ := pMessageBoxW.Call(0, uintptr(unsafe.Pointer(u16(text))),
		uintptr(unsafe.Pointer(u16(title))), flags)
	return r
}

const (
	mbOK       = 0x00000000
	mbYesNo    = 0x00000004
	mbIconInfo = 0x00000040
	mbIconQ    = 0x00000020
	idYes      = 6
)

func installDir() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, "AppData", "Roaming")
	}
	return filepath.Join(base, "AnsFlow")
}

func run(name string, args ...string) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}

func regAdd(key, name, typ, value string) {
	run("reg", "add", key, "/v", name, "/t", typ, "/d", value, "/f")
}

func killApp() {
	// stop any running AnsFlow (installed or portable copies)
	run("taskkill", "/IM", "AnsFlow.exe", "/F")
	run("taskkill", "/IM", "AnsFlow0_*.exe", "/F")
	time.Sleep(600 * time.Millisecond)
}

func install() {
	dir := installDir()
	if msgBox("AnsFlow "+version+" install hobe ekhane:\n\n"+dir+
		"\n\nInstall korte chao?", "AnsFlow Setup", mbYesNo|mbIconQ) != idYes {
		return
	}
	killApp()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		msgBox("Folder toiri kora jay nai:\n"+err.Error(), "AnsFlow Setup", mbOK)
		return
	}
	appPath := filepath.Join(dir, "AnsFlow.exe")
	if err := os.WriteFile(appPath, appBytes, 0o755); err != nil {
		msgBox("Install fail:\n"+err.Error(), "AnsFlow Setup", mbOK)
		return
	}
	// uninstaller = copy of this setup file
	self, err := os.Executable()
	uninstallPath := filepath.Join(dir, "uninstall.exe")
	if err == nil {
		if b, rerr := os.ReadFile(self); rerr == nil {
			_ = os.WriteFile(uninstallPath, b, 0o755)
		}
	}
	// Control Panel / Apps uninstall entry (per-user)
	key := `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\AnsFlow`
	regAdd(key, "DisplayName", "REG_SZ", "AnsFlow")
	regAdd(key, "DisplayVersion", "REG_SZ", version)
	regAdd(key, "Publisher", "REG_SZ", "Ans")
	regAdd(key, "InstallLocation", "REG_SZ", dir)
	regAdd(key, "DisplayIcon", "REG_SZ", appPath)
	regAdd(key, "UninstallString", "REG_SZ", `"`+uninstallPath+`"`)
	regAdd(key, "EstimatedSize", "REG_DWORD", "9000")
	regAdd(key, "NoModify", "REG_DWORD", "1")
	regAdd(key, "NoRepair", "REG_DWORD", "1")
	// start with Windows
	regAdd(`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`,
		"AnsFlow", "REG_SZ", `"`+appPath+`"`)
	// Start Menu shortcut (best effort)
	shortcut := filepath.Join(os.Getenv("APPDATA"),
		`Microsoft\Windows\Start Menu\Programs\AnsFlow.lnk`)
	ps := `$s=(New-Object -ComObject WScript.Shell).CreateShortcut('` + shortcut +
		`');$s.TargetPath='` + appPath + `';$s.WorkingDirectory='` + dir + `';$s.Save()`
	run("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command", ps)

	// launch the app
	cmd := exec.Command(appPath)
	cmd.Dir = dir
	_ = cmd.Start()
	msgBox("AnsFlow "+version+" install hoye geche ✅\n\nLocation: "+dir+
		"\nUninstall: Control Panel / Apps > AnsFlow > Uninstall",
		"AnsFlow Setup", mbOK|mbIconInfo)
}

func uninstall() {
	dir := installDir()
	if msgBox("AnsFlow total uninstall hobe?\n\nFolder, settings, startup — sob delete hoye jabe:\n"+dir,
		"AnsFlow Uninstall", mbYesNo|mbIconQ) != idYes {
		return
	}
	killApp()
	run("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`,
		"/v", "AnsFlow", "/f")
	run("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\AnsFlow`, "/f")
	shortcut := filepath.Join(os.Getenv("APPDATA"),
		`Microsoft\Windows\Start Menu\Programs\AnsFlow.lnk`)
	_ = os.Remove(shortcut)
	// hand folder deletion to a temp copy (this file lives inside the folder)
	self, err := os.Executable()
	if err == nil {
		tmp := filepath.Join(os.TempDir(), "ansflow-cleanup.exe")
		if b, rerr := os.ReadFile(self); rerr == nil {
			if os.WriteFile(tmp, b, 0o755) == nil {
				cmd := exec.Command(tmp, "/cleanup", dir)
				_ = cmd.Start()
				return
			}
		}
	}
	_ = os.RemoveAll(dir)
	msgBox("AnsFlow uninstall hoye geche.", "AnsFlow Uninstall", mbOK|mbIconInfo)
}

func cleanup(dir string) {
	time.Sleep(800 * time.Millisecond)
	for i := 0; i < 10; i++ {
		if os.RemoveAll(dir) == nil {
			if _, err := os.Stat(dir); os.IsNotExist(err) {
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	msgBox("AnsFlow total uninstall hoye geche ✅\nFolder, settings, startup — sob delete.",
		"AnsFlow Uninstall", mbOK|mbIconInfo)
	// delete self
	self, _ := os.Executable()
	run("cmd", "/c", "ping 127.0.0.1 -n 2 >nul & del /f /q \""+self+"\"")
}

func main() {
	args := strings.Join(os.Args[1:], " ")
	self, _ := os.Executable()
	base := strings.ToLower(filepath.Base(self))
	switch {
	case strings.Contains(args, "/cleanup"):
		if len(os.Args) >= 3 {
			cleanup(os.Args[2])
		}
	case strings.Contains(args, "/uninstall") || base == "uninstall.exe":
		uninstall()
	default:
		install()
	}
}
