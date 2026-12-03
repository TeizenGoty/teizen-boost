//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"sync"
)

// Auf Nicht-Windows läuft das Programm im Demo-Modus mit einer
// Schein-Registry im Speicher. Nur für Entwicklung und Tests.
type fakeSys struct {
	osFiles
	mu    sync.Mutex
	Regs  map[string]RegVal
	Calls []string
	Plan  string

	ProcName string
}

func newSys() Sys {
	return &fakeSys{Regs: map[string]RegVal{}, Plan: "381b4222-f694-41f0-9685-ff5bb260df2e"}
}

func demoMode() bool { return true }

func rkey(root, path, name string) string {
	return strings.ToLower(root + `\` + path + `\` + name)
}

func (f *fakeSys) RegGet(root, path, name string) (RegVal, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.Regs[rkey(root, path, name)]
	return v, ok, nil
}

func (f *fakeSys) RegSet(root, path, name string, v RegVal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Regs[rkey(root, path, name)] = v
	return nil
}

func (f *fakeSys) RegDel(root, path, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Regs, rkey(root, path, name))
	return nil
}

func (f *fakeSys) Run(name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, name+" "+strings.Join(args, " "))
	if name == "powercfg" && len(args) > 0 {
		switch args[0] {
		case "/getactivescheme":
			return "Power Scheme GUID: " + f.Plan + "  (Balanced)", nil
		case "/setactive":
			if args[1] == "SCHEME_MIN" {
				f.Plan = "8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c"
			} else {
				f.Plan = args[1]
			}
		}
	}
	return "", nil
}

func (f *fakeSys) PS(script string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, "PS "+script)
	if strings.Contains(script, "Get-Process -Id") {
		return f.ProcName, nil
	}
	if strings.Contains(script, "NameServer") {
		return `[{"alias":"Ethernet","ns":""}]`, nil
	}
	if strings.Contains(script, "RegistryKeyword $k") {
		return `[{"alias":"Ethernet","kw":"*EEE","val":"1"},{"alias":"Ethernet","kw":"*InterruptModeration","val":"1"}]`, nil
	}
	if strings.Contains(script, "Get-NetAdapterPowerManagement") {
		return `[{"alias":"Ethernet","st":"Enabled"}]`, nil
	}
	return "", nil
}

func (f *fakeSys) IsAdmin() bool { return true }

func relaunchAsAdmin() bool { return false }

func openBrowser(url string) { _ = exec.Command("xdg-open", url).Start() }

func pingArgs(host string, count int) (string, []string) {
	return "ping", []string{"-c", itoa(count), "-W", "1", host}
}

var _ = os.Getenv

func hiddenCmd(c *exec.Cmd) *exec.Cmd { return c }

func showMsg(title, text string, warn bool) { println(title + ": " + text) }

func selfInstall() (bool, error) { return false, nil }
