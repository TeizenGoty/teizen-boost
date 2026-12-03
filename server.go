package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

//go:embed web/index.html
var indexHTML string

type App struct {
	sys      Sys
	st       *Store
	token    string
	addr     string
	lastBeat atomic.Int64 // Unix-Nanosekunden des letzten Lebenszeichens der Seite
	byeAt    atomic.Int64 // Seite wurde geschlossen (pagehide)
}

func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (a *App) tweaks() []Tweak { return BuildTweaks(a.st.Cfg, a.sys) }

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", a.index)
	api := func(p string, h http.HandlerFunc) { mux.HandleFunc(p, a.guard(h)) }
	api("/api/state", a.state)
	api("/api/config", a.config)
	api("/api/detect", a.detect)
	api("/api/browse", a.browse)
	api("/api/apply", a.apply)
	api("/api/restore", a.restore)
	api("/api/probe", a.probe)
	api("/api/dns/bench", a.dnsBench)
	api("/api/bloat", a.bloat)
	api("/api/procs", a.procs)
	api("/api/kill", a.kill)
	api("/api/ping1", a.ping1)
	api("/api/dns/apply", a.dnsApply)
	api("/api/clean", a.clean)
	api("/api/restorepoint", a.restorePoint)
	api("/api/update/check", a.updateCheck)
	api("/api/update/apply", a.updateApply)
	api("/api/autoupdate", a.autoUpdate)
	api("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		a.lastBeat.Store(time.Now().UnixNano())
		writeJSON(w, map[string]bool{"ok": true})
	})
	// sendBeacon kann keine eigenen Header senden: hier reicht das Strict-Cookie plus Host-Prüfung.
	mux.HandleFunc("/api/bye", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("tb")
		if r.Host != a.addr || err != nil || c.Value != a.token || r.Method != http.MethodPost {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		a.byeAt.Store(time.Now().UnixNano())
		w.WriteHeader(http.StatusNoContent)
	})
	api("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]bool{"ok": true})
		go func() { time.Sleep(200 * time.Millisecond); os.Exit(0) }()
	})
	return mux
}

// Das Programm läuft mit Administratorrechten. Damit keine fremde Webseite im
// Browser Befehle an diesen lokalen Server schicken kann (auch nicht per DNS-Rebinding),
// prüfen wir Host-Header, Cookie und ein Token im Header.
func (a *App) guard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Host != a.addr {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		c, err := r.Cookie("tb")
		if err != nil || c.Value != a.token || r.Header.Get("X-TB") != a.token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		h(w, r)
	}
}

func (a *App) index(w http.ResponseWriter, r *http.Request) {
	if r.Host != a.addr || r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("t") != a.token {
		http.Error(w, "Bitte das Programm Teizen Boost neu starten.", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "tb", Value: a.token, HttpOnly: true, SameSite: http.SameSiteStrictMode, Path: "/"})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(strings.ReplaceAll(indexHTML, "{{TOKEN}}", a.token)))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	return json.NewDecoder(r.Body).Decode(v)
}

type tweakView struct {
	ID          string   `json:"id"`
	Group       string   `json:"group"`
	Title       string   `json:"title"`
	Desc        string   `json:"desc"`
	Impact      string   `json:"impact"`
	Reboot      bool     `json:"reboot"`
	Recommended bool     `json:"recommended"`
	Unavailable string   `json:"unavailable"`
	Applied     bool     `json:"applied"`
	Preview     []string `json:"preview"`
}

func (a *App) state(w http.ResponseWriter, r *http.Request) {
	var tv []tweakView
	for _, t := range a.tweaks() {
		v := tweakView{ID: t.ID, Group: t.Group, Title: t.Title, Desc: t.Desc, Impact: t.Impact,
			Reboot: t.Reboot, Recommended: t.Recommended, Unavailable: t.Unavailable, Applied: a.st.IsApplied(t.ID), Preview: []string{}}
		for _, act := range t.Actions {
			v.Preview = append(v.Preview, act.Describe()...)
		}
		tv = append(tv, v)
	}
	conn, _ := a.sys.PS(`Get-NetAdapter -Physical | Where-Object Status -eq 'Up' | Select-Object -First 1 Name,MediaType,LinkSpeed | ConvertTo-Json -Compress`)
	a.st.mu.Lock()
	dnsApplied := a.st.find("dns") >= 0
	nb := len(a.st.Backups)
	a.st.mu.Unlock()
	writeJSON(w, map[string]any{
		"admin": a.sys.IsAdmin(), "demo": demoMode(), "cpu": cpuName(a.sys),
		"config": a.st.Cfg, "tweaks": tv, "dnsApplied": dnsApplied, "backups": nb,
		"connection": conn, "dataDir": a.st.dir, "version": version,
	})
}

func (a *App) config(w http.ResponseWriter, r *http.Request) {
	var c Config
	if err := readJSON(r, &c); err != nil {
		http.Error(w, "bad json", 400)
		return
	}
	// Nur sinnvolle Werte übernehmen
	for _, p := range []string{c.RetracExe, c.FortniteExe, c.ValorantExe} {
		if p != "" && !strings.HasSuffix(strings.ToLower(p), ".exe") {
			writeJSON(w, map[string]any{"ok": false, "error": "Der Pfad muss auf eine .exe zeigen."})
			return
		}
	}
	var custom []Target
	for _, t := range c.Custom {
		t.Host = strings.TrimSpace(t.Host)
		t.Name = strings.TrimSpace(t.Name)
		if t.Host == "" {
			continue
		}
		if t.Name == "" {
			t.Name = t.Host
		}
		custom = append(custom, t)
	}
	a.st.mu.Lock()
	a.st.Cfg.RetracExe = strings.TrimSpace(c.RetracExe)
	a.st.Cfg.FortniteExe = strings.TrimSpace(c.FortniteExe)
	a.st.Cfg.ValorantExe = strings.TrimSpace(c.ValorantExe)
	if c.ConfigDir != "" {
		a.st.Cfg.ConfigDir = strings.TrimSpace(c.ConfigDir)
	}
	a.st.Cfg.Custom = custom
	err := a.st.saveCfg()
	a.st.mu.Unlock()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// Prozessname und Dateiname je Spiel.
var gameExe = map[string]string{
	"retrac":   "FortniteClient-Win64-Shipping.exe",
	"fortnite": "FortniteClient-Win64-Shipping.exe",
	"valorant": "VALORANT-Win64-Shipping.exe",
}

// detect sucht die Spiel-exe: laufender Prozess, Launcher-Dateien, dann übliche Ordner.
func (a *App) detect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Game string `json:"game"`
	}
	_ = readJSON(r, &req)
	name, ok := gameExe[req.Game]
	if !ok {
		http.Error(w, "unknown game", 400)
		return
	}
	proc := strings.TrimSuffix(name, ".exe")
	out, _ := a.sys.PS(`(Get-Process ` + proc + ` -ErrorAction SilentlyContinue | Select-Object -First 1).Path`)
	out = strings.TrimSpace(out)
	if strings.HasSuffix(strings.ToLower(out), ".exe") {
		writeJSON(w, map[string]any{"found": []string{out}, "how": "läuft gerade"})
		return
	}
	var found []string
	switch req.Game {
	case "fortnite":
		found = append(found, epicInstall("Fortnite", `FortniteGame\Binaries\Win64\`+name)...)
	case "valorant":
		found = append(found, riotInstall(name)...)
	}
	if len(found) > 0 {
		writeJSON(w, map[string]any{"found": found, "how": "aus dem Launcher gelesen"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	for _, root := range searchRoots() {
		walkLimited(ctx, root, 6, name, &found)
		if len(found) >= 6 {
			break
		}
	}
	writeJSON(w, map[string]any{"found": found, "how": "gesucht"})
}

// epicInstall liest die Manifeste des Epic Launchers (dort steht der Installationsordner).
func epicInstall(app, rel string) []string {
	base := os.Getenv("ProgramData")
	if base == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(base, "Epic", "EpicGamesLauncher", "Data", "Manifests", "*.item"))
	var out []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var m struct {
			AppName         string `json:"AppName"`
			DisplayName     string `json:"DisplayName"`
			InstallLocation string `json:"InstallLocation"`
		}
		if json.Unmarshal(b, &m) != nil || m.InstallLocation == "" {
			continue
		}
		if strings.EqualFold(m.AppName, app) || strings.EqualFold(m.DisplayName, app) {
			p := filepath.Join(m.InstallLocation, rel)
			if _, err := os.Stat(p); err == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

// riotInstall sucht Valorant an den üblichen Riot-Orten.
func riotInstall(name string) []string {
	rel := filepath.Join("VALORANT", "live", "ShooterGame", "Binaries", "Win64", name)
	var bases []string
	if pd := os.Getenv("ProgramData"); pd != "" {
		if b, err := os.ReadFile(filepath.Join(pd, "Riot Games", "RiotClientInstalls.json")); err == nil {
			var m map[string]any
			if json.Unmarshal(b, &m) == nil {
				for _, v := range m {
					if s, ok := v.(string); ok && strings.HasSuffix(strings.ToLower(s), ".exe") {
						bases = append(bases, filepath.Dir(filepath.Dir(s))) // ...\Riot Games
					}
				}
			}
		}
	}
	for _, d := range "CDEFGH" {
		bases = append(bases, string(d)+`:\Riot Games`)
	}
	var out []string
	seen := map[string]bool{}
	for _, b := range bases {
		p := filepath.Join(b, rel)
		if seen[strings.ToLower(p)] {
			continue
		}
		seen[strings.ToLower(p)] = true
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// browse öffnet den normalen Windows-Dateidialog und gibt den gewählten Pfad zurück.
func (a *App) browse(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Game string `json:"game"`
	}
	_ = readJSON(r, &req)
	name, ok := gameExe[req.Game]
	if !ok {
		http.Error(w, "unknown game", 400)
		return
	}
	script := `Add-Type -AssemblyName System.Windows.Forms; ` +
		`$f=New-Object System.Windows.Forms.Form; $f.TopMost=$true; ` +
		`$d=New-Object System.Windows.Forms.OpenFileDialog; $d.Title=` + psq("Wähle "+name) +
		`; $d.Filter='Programme (*.exe)|*.exe'; $d.FileName=` + psq(name) +
		`; if($d.ShowDialog($f) -eq 'OK'){ $d.FileName }`
	out, _ := a.sys.PS(script)
	out = strings.TrimSpace(out)
	if !strings.HasSuffix(strings.ToLower(out), ".exe") {
		writeJSON(w, map[string]any{"path": ""})
		return
	}
	writeJSON(w, map[string]any{"path": out})
}

func searchRoots() []string {
	var roots []string
	if h, err := os.UserHomeDir(); err == nil {
		for _, d := range []string{"Downloads", "Desktop", "Documents", "Games"} {
			roots = append(roots, filepath.Join(h, d))
		}
	}
	for _, d := range "CDEFGH" {
		roots = append(roots, string(d)+`:\`)
	}
	return roots
}

var skipDirs = map[string]bool{"windows": true, "$recycle.bin": true, "system volume information": true,
	"programdata": true, "appdata": true, "node_modules": true, ".git": true}

func walkLimited(ctx context.Context, root string, depth int, name string, found *[]string) {
	if ctx.Err() != nil || depth < 0 {
		return
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range ents {
		if ctx.Err() != nil {
			return
		}
		p := filepath.Join(root, e.Name())
		if e.IsDir() {
			if skipDirs[strings.ToLower(e.Name())] {
				continue
			}
			walkLimited(ctx, p, depth-1, name, found)
		} else if strings.EqualFold(e.Name(), name) {
			*found = append(*found, p)
		}
	}
}

type result struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (a *App) apply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil {
		http.Error(w, "bad json", 400)
		return
	}
	if !a.sys.IsAdmin() {
		writeJSON(w, map[string]any{"error": "Keine Administratorrechte. Bitte Programm als Administrator starten."})
		return
	}
	by := map[string]Tweak{}
	for _, t := range a.tweaks() {
		by[t.ID] = t
	}
	var res []result
	reboot := false
	runR, runF, runV := a.gameRunning("FortniteClient-Win64-Shipping.exe"), false, a.gameRunning("VALORANT-Win64-Shipping.exe")
	runF = runR
	for _, id := range req.IDs {
		t, ok := by[id]
		switch {
		case ok && ((runR && strings.HasPrefix(id, "r_")) || (runF && strings.HasPrefix(id, "f_")) || (runV && strings.HasPrefix(id, "v_"))):
			res = append(res, result{id, false, "Das Spiel läuft gerade. Bitte komplett schließen und dann nochmal anwenden. Die Windows-Einstellung wirkt erst beim nächsten Start."})
		case !ok:
			res = append(res, result{id, false, "unbekannt"})
		case t.Unavailable != "":
			res = append(res, result{id, false, t.Unavailable})
		default:
			if err := a.st.Apply(a.sys, id, t.Actions); err != nil {
				res = append(res, result{id, false, err.Error()})
			} else {
				res = append(res, result{id, true, ""})
				reboot = reboot || t.Reboot
			}
		}
	}
	writeJSON(w, map[string]any{"results": res, "reboot": reboot})
}

func (a *App) gameRunning(exe string) bool {
	out, _ := a.sys.Run("tasklist", "/FI", "IMAGENAME eq "+exe, "/NH")
	return strings.Contains(strings.ToLower(out), strings.ToLower(exe))
}

func (a *App) restore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	_ = readJSON(r, &req)
	errs := a.st.Restore(a.sys, req.IDs)
	var msgs []string
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}
	writeJSON(w, map[string]any{"ok": len(errs) == 0, "errors": msgs})
}

func (a *App) probe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Group string `json:"group"`
		Count int    `json:"count"`
	}
	_ = readJSON(r, &req)
	if req.Count < 3 || req.Count > 30 {
		req.Count = 10
	}
	ts := epicRegions
	switch req.Group {
	case "custom":
		ts = a.st.Cfg.Custom
	case "valorant":
		ts = valorantRegions
	}
	if len(ts) == 0 {
		writeJSON(w, map[string]any{"results": []ProbeResult{}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	writeJSON(w, map[string]any{"results": ProbeAll(ctx, ts, req.Count)})
}

func (a *App) updateCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	info, err := CheckUpdate(ctx)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "Update-Server nicht erreichbar: " + err.Error(), "version": version})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "version": version, "update": info})
}

func (a *App) updateApply(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	restarting, info, err := RunUpdate(ctx)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !restarting {
		writeJSON(w, map[string]any{"ok": true, "uptodate": true})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "restarting": true, "version": info.Version})
	go func() { time.Sleep(500 * time.Millisecond); os.Exit(0) }()
}

func (a *App) autoUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On bool `json:"on"`
	}
	_ = readJSON(r, &req)
	a.st.mu.Lock()
	a.st.Cfg.AutoUpdate = req.On
	err := a.st.saveCfg()
	a.st.mu.Unlock()
	writeJSON(w, map[string]any{"ok": err == nil})
}

type procInfo struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	MB   int    `json:"mb"`
	CPU  int    `json:"cpu"`
}

// Diese Prozesse werden nie beendet (Windows selbst, Sicherheit, Spiele, dieses Programm).
var protectedProcs = map[string]bool{
	"system": true, "idle": true, "registry": true, "smss": true, "csrss": true, "wininit": true, "winlogon": true,
	"services": true, "lsass": true, "svchost": true, "dwm": true, "explorer": true, "fontdrvhost": true,
	"sihost": true, "taskhostw": true, "ctfmon": true, "memcompression": true, "msmpeng": true, "securityhealthservice": true,
	"nissrv": true, "audiodg": true, "spoolsv": true, "runtimebroker": true, "searchhost": true, "startmenuexperiencehost": true,
	"teizenboost": true, "fortniteclient-win64-shipping": true, "valorant-win64-shipping": true, "vgc": true, "vgtray": true,
	"easyanticheat": true, "easyanticheat_eos": true, "epicgameslauncher": true, "riotclientservices": true,
	"powershell": true, "cmd": true, "conhost": true,
}

func (a *App) procs(w http.ResponseWriter, r *http.Request) {
	out, err := a.sys.PS(`Get-Process | Sort-Object WS -Descending | Select-Object -First 25 Id,ProcessName,@{n='mb';e={[int]($_.WS/1MB)}},@{n='cpu';e={[int]$_.CPU}} | ConvertTo-Json -Compress`)
	if err != nil && out == "" {
		writeJSON(w, map[string]any{"procs": []procInfo{}, "error": "Prozessliste nicht lesbar"})
		return
	}
	var raw []struct {
		Id          int    `json:"Id"`
		ProcessName string `json:"ProcessName"`
		MB          int    `json:"mb"`
		CPU         int    `json:"cpu"`
	}
	if json.Unmarshal([]byte(out), &raw) != nil {
		var one struct {
			Id          int    `json:"Id"`
			ProcessName string `json:"ProcessName"`
			MB          int    `json:"mb"`
			CPU         int    `json:"cpu"`
		}
		if json.Unmarshal([]byte(out), &one) == nil && one.ProcessName != "" {
			raw = append(raw, one)
		}
	}
	list := []procInfo{}
	for _, p := range raw {
		list = append(list, procInfo{p.Id, p.ProcessName, p.MB, p.CPU})
	}
	writeJSON(w, map[string]any{"procs": list, "protected": protectedProcs})
}

func (a *App) kill(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int `json:"id"`
	}
	if err := readJSON(r, &req); err != nil || req.ID <= 4 {
		writeJSON(w, map[string]any{"ok": false, "error": "ungültig"})
		return
	}
	// Name immer frisch nachschlagen: nie dem Namen aus der Anfrage vertrauen.
	name, _ := a.sys.PS("(Get-Process -Id " + itoa(req.ID) + " -ErrorAction SilentlyContinue).ProcessName")
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "\r\n") {
		writeJSON(w, map[string]any{"ok": false, "error": "Prozess nicht gefunden"})
		return
	}
	if protectedProcs[strings.ToLower(name)] {
		writeJSON(w, map[string]any{"ok": false, "error": name + " ist geschützt und wird nie beendet."})
		return
	}
	if _, err := a.sys.PS("Stop-Process -Id " + itoa(req.ID) + " -Force -ErrorAction Stop"); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "Konnte " + name + " nicht beenden"})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "name": name})
}

// ping1 liefert eine einzelne Messung für das Live-Diagramm.
func (a *App) ping1(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Host string `json:"host"`
	}
	_ = readJSON(r, &req)
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	res := Probe(ctx, Target{"live", strings.TrimSpace(req.Host)}, 1)
	writeJSON(w, map[string]any{"ms": res.Avg, "ok": res.Recv > 0, "err": res.Err})
}

func (a *App) bloat(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	// Cloudflare bietet einen öffentlichen Speedtest-Endpunkt. 1.1.1.1 dient als Ping-Ziel.
	writeJSON(w, BufferbloatTest(ctx, "1.1.1.1", "https://speed.cloudflare.com/__down?bytes=100000000"))
}

func (a *App) dnsBench(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	writeJSON(w, map[string]any{"results": BenchDNSAll(ctx)})
}

func (a *App) dnsApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Servers []string `json:"servers"`
		Reset   bool     `json:"reset"`
	}
	if err := readJSON(r, &req); err != nil {
		http.Error(w, "bad json", 400)
		return
	}
	if !a.sys.IsAdmin() {
		writeJSON(w, map[string]any{"ok": false, "error": "Keine Administratorrechte."})
		return
	}
	if req.Reset {
		errs := a.st.Restore(a.sys, []string{"dns"})
		writeJSON(w, map[string]any{"ok": len(errs) == 0})
		return
	}
	if len(req.Servers) == 0 || len(req.Servers) > 2 {
		writeJSON(w, map[string]any{"ok": false, "error": "1 oder 2 DNS-Adressen angeben."})
		return
	}
	// Erst den alten DNS-Eintrag zurücknehmen, damit das Original erhalten bleibt.
	if a.st.IsApplied("dns") {
		_ = a.st.Restore(a.sys, []string{"dns"})
	}
	if err := a.st.Apply(a.sys, "dns", []Action{DnsAction{Servers: req.Servers}}); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// Nur diese Programme darf der „Vor dem Match aufräumen“-Knopf beenden.
var cleanable = []string{"OneDrive.exe", "Teams.exe", "ms-teams.exe", "Widgets.exe", "YourPhone.exe", "PhoneExperienceHost.exe", "GameBarPresenceWriter.exe"}

var safeName = regexp.MustCompile(`^[A-Za-z0-9._-]+\.exe$`)

func (a *App) clean(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Names []string `json:"names"`
	}
	_ = readJSON(r, &req)
	allowed := map[string]bool{}
	for _, n := range cleanable {
		allowed[strings.ToLower(n)] = true
	}
	var closed []string
	for _, n := range req.Names {
		if !safeName.MatchString(n) || !allowed[strings.ToLower(n)] {
			continue
		}
		if _, err := a.sys.Run("taskkill", "/IM", n, "/F"); err == nil {
			closed = append(closed, n)
		}
	}
	writeJSON(w, map[string]any{"closed": closed, "list": cleanable})
}

func (a *App) restorePoint(w http.ResponseWriter, r *http.Request) {
	out, err := a.sys.PS(`Checkpoint-Computer -Description 'Teizen Boost' -RestorePointType MODIFY_SETTINGS -ErrorAction Stop`)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "Wiederherstellungspunkt nicht möglich (Systemschutz aus, oder in den letzten 24 Stunden schon einer erstellt). " + strings.TrimSpace(out)})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func serve(a *App) (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	a.addr = ln.Addr().String()
	srv := &http.Server{Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return fmt.Sprintf("http://%s/?t=%s", a.addr, a.token), nil
}

var _ = fs.ErrNotExist

// autoFillPaths trägt beim Start die Pfade zu Fortnite und Valorant selbst ein (aus Epic- und Riot-Dateien, schnell).
func (a *App) autoFillPaths() {
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	changed := false
	if a.st.Cfg.FortniteExe == "" {
		if f := epicInstall("Fortnite", `FortniteGame\Binaries\Win64\`+gameExe["fortnite"]); len(f) > 0 {
			a.st.Cfg.FortniteExe, changed = f[0], true
		}
	}
	if a.st.Cfg.ValorantExe == "" {
		if f := riotInstall(gameExe["valorant"]); len(f) > 0 {
			a.st.Cfg.ValorantExe, changed = f[0], true
		}
	}
	if changed {
		_ = a.st.saveCfg()
	}
}
