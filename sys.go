package main

import (
	"os"
)

// RegVal ist ein Registry-Wert (DWORD oder String).
type RegVal struct {
	Kind string `json:"k"` // "dword" | "sz"
	D    uint32 `json:"d,omitempty"`
	S    string `json:"s,omitempty"`
}

func DW(v uint32) RegVal { return RegVal{Kind: "dword", D: v} }
func SZ(v string) RegVal { return RegVal{Kind: "sz", S: v} }

// Sys kapselt alles, was das System verändert. So lässt sich die Logik
// (Backup, Restore, Ini-Merge) auch ohne Windows testen.
type Sys interface {
	RegGet(root, path, name string) (RegVal, bool, error)
	RegSet(root, path, name string, v RegVal) error
	RegDel(root, path, name string) error
	Run(name string, args ...string) (string, error)
	PS(script string) (string, error)
	IsAdmin() bool

	ReadFile(p string) ([]byte, bool, error)
	WriteFile(p string, b []byte) error
	Remove(p string) error
	ReadOnly(p string) (bool, error)
	SetReadOnly(p string, ro bool) error
}

// osFiles: Dateizugriff, auf allen Systemen gleich.
type osFiles struct{}

func (osFiles) ReadFile(p string) ([]byte, bool, error) {
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (osFiles) WriteFile(p string, b []byte) error {
	if err := os.MkdirAll(dirOf(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o666)
}

func (osFiles) Remove(p string) error {
	err := os.Remove(p)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (osFiles) ReadOnly(p string) (bool, error) {
	st, err := os.Stat(p)
	if err != nil {
		return false, err
	}
	return st.Mode().Perm()&0o200 == 0, nil
}

func (osFiles) SetReadOnly(p string, ro bool) error {
	if ro {
		return os.Chmod(p, 0o444)
	}
	return os.Chmod(p, 0o666)
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '\\' || p[i] == '/' {
			return p[:i]
		}
	}
	return "."
}
