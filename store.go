package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Target struct {
	Name string `json:"name"`
	Host string `json:"host"`
}

type Config struct {
	RetracExe   string   `json:"retracExe"`   // voller Pfad zur FortniteClient-Win64-Shipping.exe von Retrac
	FortniteExe string   `json:"fortniteExe"` // offizielles Fortnite
	ValorantExe string   `json:"valorantExe"` // VALORANT-Win64-Shipping.exe
	ConfigDir   string   `json:"configDir"`   // Ordner mit GameUserSettings.ini / Engine.ini
	Custom      []Target `json:"custom"`      // eigene Server (z.B. Retrac)
	AutoUpdate  bool     `json:"autoUpdate"`  // beim Start automatisch aktualisieren
}

type Entry struct {
	ID      string            `json:"id"`
	Time    time.Time         `json:"time"`
	Kinds   []string          `json:"kinds"`
	Specs   []json.RawMessage `json:"specs"`
	Saved   []json.RawMessage `json:"saved"`
	Applied []bool            `json:"applied"`
}

type Store struct {
	mu      sync.Mutex
	dir     string
	Cfg     Config
	Backups []Entry
}

func dataDir() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "TeizenBoost")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".teizenboost")
}

func defaultConfigDir() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "FortniteGame", "Saved", "Config", "WindowsClient")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".teizenboost-demo", "WindowsClient")
}

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	st := &Store{dir: dir}
	st.Cfg = Config{
		AutoUpdate: true,
		ConfigDir:  defaultConfigDir(),
		// Diese Adresse stand im Aeox-Video als „Retrac server“. Bitte selbst prüfen und bei Bedarf ändern.
		Custom: []Target{{Name: "Retrac (aus dem Aeox-Video, bitte prüfen)", Host: "57.128.43.117"}},
	}
	if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		_ = json.Unmarshal(b, &st.Cfg)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "backup.json")); err == nil {
		_ = json.Unmarshal(b, &st.Backups)
	}
	return st, nil
}

func (st *Store) saveCfg() error {
	return atomicWrite(filepath.Join(st.dir, "config.json"), mustJSON(st.Cfg))
}

func (st *Store) saveBackups() error {
	b, _ := json.MarshalIndent(st.Backups, "", " ")
	return atomicWrite(filepath.Join(st.dir, "backup.json"), b)
}

func atomicWrite(p string, b []byte) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (st *Store) find(id string) int {
	for i, e := range st.Backups {
		if e.ID == id {
			return i
		}
	}
	return -1
}

func (st *Store) IsApplied(id string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.find(id) >= 0
}

// Apply wendet eine Tweak-Aktionsliste an. Erst wird für ALLE Aktionen der
// Originalzustand gesichert, erst dann wird etwas verändert. Schlägt eine
// Aktion fehl, werden die schon gemachten wieder zurückgenommen.
func (st *Store) Apply(s Sys, id string, acts []Action) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.find(id) >= 0 {
		return fmt.Errorf("schon angewendet")
	}
	e := Entry{ID: id, Time: time.Now()}
	for _, a := range acts {
		sv, err := a.Capture(s)
		if err != nil {
			return err
		}
		e.Kinds = append(e.Kinds, a.Kind())
		e.Specs = append(e.Specs, mustJSON(a))
		e.Saved = append(e.Saved, sv)
		e.Applied = append(e.Applied, false)
	}
	// Backup zuerst auf die Platte, dann ändern: bricht das Programm mittendrin ab, ist alles rückgängig machbar.
	st.Backups = append(st.Backups, e)
	idx := len(st.Backups) - 1
	if err := st.saveBackups(); err != nil {
		st.Backups = st.Backups[:idx]
		return fmt.Errorf("Backup konnte nicht gespeichert werden: %v", err)
	}
	for i, a := range acts {
		if err := a.Do(s); err != nil {
			for j := i; j >= 0; j-- {
				_ = a2(acts, j).Undo(s, e.Saved[j])
			}
			st.Backups = st.Backups[:idx]
			_ = st.saveBackups()
			return err
		}
		st.Backups[idx].Applied[i] = true
	}
	return st.saveBackups()
}

func a2(acts []Action, i int) Action { return acts[i] }

// Restore macht einen Tweak rückgängig (ids leer = alles, in umgekehrter Reihenfolge).
func (st *Store) Restore(s Sys, ids []string) []error {
	st.mu.Lock()
	defer st.mu.Unlock()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var errs []error
	for i := len(st.Backups) - 1; i >= 0; i-- {
		e := st.Backups[i]
		if len(ids) > 0 && !want[e.ID] {
			continue
		}
		failed := false
		for j := len(e.Specs) - 1; j >= 0; j-- {
			act, err := decodeAction(e.Kinds[j], e.Specs[j])
			if err == nil {
				err = act.Undo(s, e.Saved[j])
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %v", e.ID, err))
				failed = true
			}
		}
		if !failed {
			st.Backups = append(st.Backups[:i], st.Backups[i+1:]...)
		}
	}
	if err := st.saveBackups(); err != nil {
		errs = append(errs, err)
	}
	return errs
}
