//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type winSys struct{ osFiles }

func newSys() Sys { return &winSys{} }

func demoMode() bool { return false }

func rootKey(root string) registry.Key {
	if root == "HKLM" {
		return registry.LOCAL_MACHINE
	}
	return registry.CURRENT_USER
}

func (winSys) RegGet(root, path, name string) (RegVal, bool, error) {
	k, err := registry.OpenKey(rootKey(root), path, registry.QUERY_VALUE)
	if err != nil {
		if err == registry.ErrNotExist {
			return RegVal{}, false, nil
		}
		return RegVal{}, false, nil
	}
	defer k.Close()
	_, typ, err := k.GetValue(name, nil)
	if err != nil {
		return RegVal{}, false, nil
	}
	switch typ {
	case registry.DWORD:
		v, _, err := k.GetIntegerValue(name)
		if err != nil {
			return RegVal{}, false, err
		}
		return DW(uint32(v)), true, nil
	case registry.SZ, registry.EXPAND_SZ:
		v, _, err := k.GetStringValue(name)
		if err != nil {
			return RegVal{}, false, err
		}
		return SZ(v), true, nil
	}
	return RegVal{}, false, nil
}

func (winSys) RegSet(root, path, name string, v RegVal) error {
	k, _, err := registry.CreateKey(rootKey(root), path, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if v.Kind == "dword" {
		return k.SetDWordValue(name, v.D)
	}
	return k.SetStringValue(name, v.S)
}

func (winSys) RegDel(root, path, name string) error {
	k, err := registry.OpenKey(rootKey(root), path, registry.SET_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()
	err = k.DeleteValue(name)
	if err == registry.ErrNotExist {
		return nil
	}
	return err
}

func hidden(c *exec.Cmd) *exec.Cmd {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return c
}

func (winSys) Run(name string, args ...string) (string, error) {
	out, err := hidden(exec.Command(name, args...)).CombinedOutput()
	return string(out), err
}

func (winSys) PS(script string) (string, error) {
	out, err := hidden(exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-STA",
		"-ExecutionPolicy", "Bypass", "-Command", script)).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (winSys) IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// relaunchAsAdmin startet die exe mit UAC-Abfrage neu.
func relaunchAsAdmin() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	args, _ := syscall.UTF16PtrFromString(strings.Join(os.Args[1:], " "))
	return windows.ShellExecute(0, verb, file, args, nil, windows.SW_NORMAL) == nil
}

func openBrowser(url string) {
	// Eigenes App-Fenster (ohne Tabs und Adressleiste) mit Edge oder Chrome, die fast jeder Windows-PC hat.
	pf, pf86, la := os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")
	cands := []string{
		pf86 + `\Microsoft\Edge\Application\msedge.exe`,
		pf + `\Microsoft\Edge\Application\msedge.exe`,
		pf + `\Google\Chrome\Application\chrome.exe`,
		pf86 + `\Google\Chrome\Application\chrome.exe`,
		la + `\Google\Chrome\Application\chrome.exe`,
	}
	for _, exe := range cands {
		if exe == "" || exe[0] == '\\' {
			continue
		}
		if _, err := os.Stat(exe); err != nil {
			continue
		}
		prof := la + `\TeizenBoost\window`
		cmd := exec.Command(exe, "--app="+url, "--window-size=1150,880", "--user-data-dir="+prof,
			"--no-first-run", "--no-default-browser-check", "--disable-features=Translate")
		if cmd.Start() == nil {
			return
		}
	}
	if err := hidden(exec.Command("rundll32", "url.dll,FileProtocolHandler", url)).Start(); err != nil {
		_ = hidden(exec.Command("cmd", "/c", "start", "", url)).Start()
	}
}

// showMsg zeigt ein Windows-Meldungsfenster (immer sichtbar, auch ohne Konsole).
func showMsg(title, text string, warn bool) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(title)
	flags := uint32(0x40 | 0x40000) // Info-Symbol, im Vordergrund
	if warn {
		flags = 0x30 | 0x40000
	}
	_, _ = windows.MessageBox(0, t, c, flags)
}

func pingArgs(host string, count int) (string, []string) {
	return "ping", []string{"-n", itoa(count), "-w", "1000", host}
}

func hiddenCmd(c *exec.Cmd) *exec.Cmd { return hidden(c) }

// selfInstall kopiert die exe nach %LOCALAPPDATA%\Programs\TeizenBoost, legt Verknüpfungen an
// und startet von dort. Gibt true zurück, wenn der Prozess danach beendet werden soll.
func selfInstall() (bool, error) {
	la := os.Getenv("LOCALAPPDATA")
	if la == "" {
		return false, fmt.Errorf("LOCALAPPDATA fehlt")
	}
	dir := filepath.Join(la, "Programs", "TeizenBoost")
	target := filepath.Join(dir, "TeizenBoost.exe")
	self, err := os.Executable()
	if err != nil {
		return false, err
	}
	if strings.EqualFold(filepath.Clean(self), filepath.Clean(target)) {
		return false, nil // läuft schon von dort
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	// Nie auf eine ältere Version zurückfallen: die installierte Version steht in version.txt.
	if b, err := os.ReadFile(filepath.Join(dir, "version.txt")); err == nil {
		if installed := strings.TrimSpace(string(b)); installed != "" && !newerThan(version, installed) {
			if _, err := os.Stat(target); err == nil {
				return true, relaunch(target)
			}
		}
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return false, err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return false, err
	}
	_ = os.Remove(target + ".old")
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, target+".old"); err != nil {
			_ = os.Remove(tmp)
			return false, err // läuft vermutlich gerade
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		return false, err
	}
	_ = os.WriteFile(filepath.Join(dir, "version.txt"), []byte(version), 0o644)
	ps := `$s=New-Object -ComObject WScript.Shell; ` +
		`foreach($p in @(` + psq(filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Teizen Boost.lnk")) + `, (Join-Path ([Environment]::GetFolderPath('Desktop')) 'Teizen Boost.lnk'))){ ` +
		`$l=$s.CreateShortcut($p); $l.TargetPath=` + psq(target) + `; $l.WorkingDirectory=` + psq(dir) + `; $l.Description='Teizen Boost'; $l.Save() }`
	_, _ = winSys{}.PS(ps)
	return true, relaunch(target)
}
