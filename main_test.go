//go:build !windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func newTestApp(t *testing.T) (*App, *fakeSys, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := OpenStore(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	st.Cfg.ConfigDir = filepath.Join(dir, "cfg")
	st.Cfg.RetracExe = `C:\Retrac\FortniteGame\Binaries\Win64\FortniteClient-Win64-Shipping.exe`
	fs := newSys().(*fakeSys)
	return &App{sys: fs, st: st, token: "tok"}, fs, dir
}

func TestMergeIni(t *testing.T) {
	in := "[A]\r\nx=1\r\n\r\n[/Script/FortniteGame.FortGameUserSettings]\r\nFrameRateLimit=240.000000\r\nKeep=me\r\n\r\n[B]\r\ny=2\r\n"
	out := mergeIni(in, "/Script/FortniteGame.FortGameUserSettings", []KV{{"FrameRateLimit", "0.000000"}, {"bUseVSync", "False"}})
	for _, want := range []string{"[A]\r\nx=1", "FrameRateLimit=0.000000", "Keep=me", "bUseVSync=False", "[B]\r\ny=2"} {
		if !strings.Contains(out, want) {
			t.Errorf("fehlt %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "240.000000") {
		t.Error("alter Wert noch da")
	}
	// bUseVSync muss in der richtigen Sektion stehen (vor [B])
	if strings.Index(out, "bUseVSync") > strings.Index(out, "[B]") {
		t.Error("Schlüssel in falscher Sektion")
	}
	// neue Datei
	n := mergeIni("", "SystemSettings", []KV{{"r.MotionBlurQuality", "0"}})
	if n != "[SystemSettings]\r\nr.MotionBlurQuality=0\r\n" {
		t.Errorf("neue Datei: %q", n)
	}
}

func snapshot(fs *fakeSys, cfgDir string) map[string]string {
	m := map[string]string{}
	for k, v := range fs.Regs {
		b, _ := json.Marshal(v)
		m["reg:"+k] = string(b)
	}
	ents, _ := os.ReadDir(cfgDir)
	for _, e := range ents {
		p := filepath.Join(cfgDir, e.Name())
		b, _ := os.ReadFile(p)
		ro, _ := (osFiles{}).ReadOnly(p)
		m["file:"+e.Name()] = string(b) + "|ro=" + map[bool]string{true: "1", false: "0"}[ro]
	}
	m["plan"] = fs.Plan
	return m
}

func TestApplyAllAndRestoreRoundTrip(t *testing.T) {
	a, fs, dir := newTestApp(t)
	cfg := a.st.Cfg.ConfigDir
	_ = os.MkdirAll(cfg, 0o755)
	_ = os.WriteFile(filepath.Join(cfg, "GameUserSettings.ini"), []byte("[/Script/FortniteGame.FortGameUserSettings]\r\nFrameRateLimit=144.000000\r\nMyKey=keep\r\n"), 0o644)
	// Engine.ini gibt es absichtlich nicht
	fs.RegSet("HKCU", `Control Panel\Mouse`, "MouseSpeed", SZ("1"))
	fs.RegSet("HKLM", mmcss, "SystemResponsiveness", DW(20))
	before := snapshot(fs, cfg)

	var ids []string
	for _, tw := range a.tweaks() {
		if tw.Unavailable == "" {
			ids = append(ids, tw.ID)
		}
	}
	if len(ids) < 10 {
		t.Fatalf("zu wenige Tweaks: %v", ids)
	}
	for _, tw := range a.tweaks() {
		if tw.Unavailable != "" {
			continue
		}
		if err := a.st.Apply(fs, tw.ID, tw.Actions); err != nil {
			t.Fatalf("%s: %v", tw.ID, err)
		}
	}
	mid := snapshot(fs, cfg)
	if reflect.DeepEqual(before, mid) {
		t.Fatal("Apply hat nichts verändert")
	}
	gus, _ := os.ReadFile(filepath.Join(cfg, "GameUserSettings.ini"))
	if !strings.Contains(string(gus), "FrameRateLimit=0.000000") || !strings.Contains(string(gus), "MyKey=keep") {
		t.Errorf("Ini falsch:\n%s", gus)
	}
	if ro, _ := (osFiles{}).ReadOnly(filepath.Join(cfg, "GameUserSettings.ini")); !ro {
		t.Error("Sperre nicht gesetzt")
	}
	if fs.Plan == before["plan"] {
		t.Error("Energieplan nicht gewechselt")
	}

	// Backup überlebt Neustart des Programms
	st2, _ := OpenStore(filepath.Join(dir, "data"))
	if len(st2.Backups) != len(ids) {
		t.Fatalf("Backup-Datei hat %d statt %d Einträge", len(st2.Backups), len(ids))
	}
	if errs := st2.Restore(fs, nil); len(errs) != 0 {
		t.Fatal(errs)
	}
	after := snapshot(fs, cfg)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("Zustand nach Restore anders.\nvorher:  %v\nnachher: %v", before, after)
	}
	if len(st2.Backups) != 0 {
		t.Error("Backups nicht geleert")
	}
}

func TestApplyFailureRollsBack(t *testing.T) {
	a, fs, _ := newTestApp(t)
	cfg := a.st.Cfg.ConfigDir // Ordner existiert, Datei GameUserSettings.ini nicht
	before := snapshot(fs, cfg)
	// Lock-Tweak braucht eine vorhandene Datei: muss sauber scheitern, ohne Rest
	var lock Tweak
	for _, tw := range a.tweaks() {
		if tw.ID == "r_lock" {
			lock = tw
		}
	}
	if err := a.st.Apply(fs, "r_lock", lock.Actions); err == nil {
		t.Fatal("erwartet Fehler bei fehlender Datei")
	}
	if a.st.IsApplied("r_lock") {
		t.Error("fehlgeschlagener Tweak als aktiv gemerkt")
	}
	if !reflect.DeepEqual(before, snapshot(fs, cfg)) {
		t.Error("Zustand verändert trotz Fehler")
	}
}

func TestDoubleApplyRejected(t *testing.T) {
	a, fs, _ := newTestApp(t)
	tw := BuildTweaks(a.st.Cfg, fs)[0]
	if err := a.st.Apply(fs, tw.ID, tw.Actions); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Apply(fs, tw.ID, tw.Actions); err == nil {
		t.Error("doppeltes Anwenden hätte das Original überschrieben")
	}
}

func TestUnavailableWithoutExe(t *testing.T) {
	a, fs, _ := newTestApp(t)
	a.st.Cfg.RetracExe = ""
	n := 0
	for _, tw := range BuildTweaks(a.st.Cfg, fs) {
		if tw.Group == "retrac" && tw.Unavailable != "" {
			n++
		}
	}
	if n != 4 {
		t.Errorf("erwartet 4 gesperrte Retrac-Tweaks ohne exe, war %d", n)
	}
}

func TestX3DKeepsBalancedPlan(t *testing.T) {
	a, fs, _ := newTestApp(t)
	fs.RegSet("HKLM", `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString", SZ("AMD Ryzen 7 7800X3D 8-Core Processor"))
	for _, tw := range BuildTweaks(a.st.Cfg, fs) {
		if tw.ID == "g_power" && tw.Unavailable == "" {
			t.Error("X3D müsste den Höchstleistungsplan sperren")
		}
	}
}

func TestParsePing(t *testing.T) {
	de := "Antwort von 1.2.3.4: Bytes=32 Zeit=33ms TTL=55\r\nAntwort von 1.2.3.4: Bytes=32 Zeit<1ms TTL=55\r\nZeitüberschreitung der Anforderung.\r\nAntwort von 1.2.3.4: Bytes=32 Zeit=41ms TTL=55"
	if v := parsePing(de); !reflect.DeepEqual(v, []float64{33, 0.5, 41}) {
		t.Errorf("de: %v", v)
	}
	en := "64 bytes from 1.2.3.4: icmp_seq=1 ttl=55 time=12.4 ms\n64 bytes from 1.2.3.4: icmp_seq=2 ttl=55 time=13.1 ms"
	if v := parsePing(en); !reflect.DeepEqual(v, []float64{12.4, 13.1}) {
		t.Errorf("en: %v", v)
	}
	var r ProbeResult
	r.Sent = 4
	summarize(&r, []float64{10, 20, 10})
	if r.Loss != 25 || r.Avg < 13.3 || r.Avg > 13.4 || r.Jitter != 10 {
		t.Errorf("summarize: %+v", r)
	}
}

func TestProbeRejectsBadHost(t *testing.T) {
	for _, h := range []string{"-n 5", "a;b", "x y", "", "a|b"} {
		r := Probe(t.Context(), Target{"x", h}, 3)
		if r.Err == "" {
			t.Errorf("Host %q hätte abgelehnt werden müssen", h)
		}
	}
}

func TestGuard(t *testing.T) {
	a, _, _ := newTestApp(t)
	a.addr = "127.0.0.1:5555"
	h := a.routes()
	do := func(host, cookie, hdr string) int {
		req := httptest.NewRequest("GET", "/api/state", nil)
		req.Host = host
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "tb", Value: cookie})
		}
		if hdr != "" {
			req.Header.Set("X-TB", hdr)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if c := do("127.0.0.1:5555", "tok", "tok"); c != 200 {
		t.Errorf("gültig: %d", c)
	}
	for name, c := range map[string]int{
		"fremder Host (DNS-Rebinding)": do("evil.com:5555", "tok", "tok"),
		"ohne Cookie":                  do("127.0.0.1:5555", "", "tok"),
		"ohne Header":                  do("127.0.0.1:5555", "tok", ""),
		"falsches Token":               do("127.0.0.1:5555", "tok", "x"),
	} {
		if c != 403 {
			t.Errorf("%s: erwartet 403, war %d", name, c)
		}
	}
	// Index ohne Token-Parameter
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "127.0.0.1:5555"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Errorf("index ohne t: %d", w.Code)
	}
	req = httptest.NewRequest("GET", "/?t=tok", nil)
	req.Host = "127.0.0.1:5555"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `const TOKEN="tok"`) {
		t.Errorf("index mit t: %d", w.Code)
	}
}

func TestCleanOnlyAllowlist(t *testing.T) {
	a, fs, _ := newTestApp(t)
	a.addr = "127.0.0.1:1"
	body, _ := json.Marshal(map[string]any{"names": []string{"chrome.exe", "OneDrive.exe", "..\\x.exe", "a b.exe"}})
	req := httptest.NewRequest("POST", "/api/clean", bytes.NewReader(body))
	req.Host = a.addr
	req.AddCookie(&http.Cookie{Name: "tb", Value: "tok"})
	req.Header.Set("X-TB", "tok")
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, req)
	for _, c := range fs.Calls {
		if strings.Contains(c, "chrome") || strings.Contains(c, "..") {
			t.Errorf("unerlaubter Aufruf: %s", c)
		}
	}
	found := false
	for _, c := range fs.Calls {
		if strings.Contains(c, "taskkill /IM OneDrive.exe") {
			found = true
		}
	}
	if !found {
		t.Error("OneDrive wurde nicht beendet")
	}
}

func TestGameRunningBlocksRetracTweaks(t *testing.T) {
	a, fs, _ := newTestApp(t)
	a.addr = "127.0.0.1:1"
	fs2 := &runningSys{fakeSys: fs}
	a.sys = fs2
	body, _ := json.Marshal(map[string]any{"ids": []string{"r_fps", "g_gamemode"}})
	req := httptest.NewRequest("POST", "/api/apply", bytes.NewReader(body))
	req.Host = a.addr
	req.AddCookie(&http.Cookie{Name: "tb", Value: "tok"})
	req.Header.Set("X-TB", "tok")
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, req)
	var r struct{ Results []result }
	_ = json.Unmarshal(w.Body.Bytes(), &r)
	if len(r.Results) != 2 || r.Results[0].OK || !r.Results[1].OK {
		t.Errorf("erwartet: r_fps blockiert, g_gamemode ok: %+v", r.Results)
	}
}

type runningSys struct{ *fakeSys }

func (r *runningSys) Run(name string, args ...string) (string, error) {
	if name == "tasklist" {
		return "FortniteClient-Win64-Shipping.exe  1234 Console 1 2.000.000 K", nil
	}
	return r.fakeSys.Run(name, args...)
}

func TestGradeBloat(t *testing.T) {
	for d, want := range map[float64]string{3: "A", 20: "B", 70: "C", 300: "D"} {
		if g, _ := gradeBloat(d); g != want {
			t.Errorf("delta %v: %s statt %s", d, g, want)
		}
	}
}

func TestPerGameTweaksAndQos(t *testing.T) {
	a, fs, _ := newTestApp(t)
	a.st.Cfg.FortniteExe = `C:\Epic\Fortnite\FortniteGame\Binaries\Win64\FortniteClient-Win64-Shipping.exe`
	a.st.Cfg.ValorantExe = `C:\Riot Games\VALORANT\live\ShooterGame\Binaries\Win64\VALORANT-Win64-Shipping.exe`
	ts := BuildTweaks(a.st.Cfg, fs)
	want := map[string]bool{"f_fso": false, "f_gpu": false, "f_qos": false, "v_fso": false, "v_gpu": false, "v_qos": false, "n_deliveryopt": false}
	for _, tw := range ts {
		if _, ok := want[tw.ID]; ok {
			want[tw.ID] = true
			if tw.Unavailable != "" {
				t.Errorf("%s gesperrt: %s", tw.ID, tw.Unavailable)
			}
			if err := a.st.Apply(fs, tw.ID, tw.Actions); err != nil {
				t.Errorf("%s: %v", tw.ID, err)
			}
		}
		// Anti-Cheat-Spiele: keine ini-Dateien, keine Prozess-Priorität
		if tw.Group == "fortnite" || tw.Group == "valorant" {
			for _, act := range tw.Actions {
				if k := act.Kind(); k != "reg" && k != "qos" {
					t.Errorf("%s: unerwartete Aktion %s", tw.ID, k)
				}
				if strings.Contains(strings.Join(act.Describe(), " "), "PerfOptions") {
					t.Errorf("%s: PerfOptions nicht erlaubt", tw.ID)
				}
			}
		}
	}
	for id, ok := range want {
		if !ok {
			t.Errorf("Tweak %s fehlt", id)
		}
	}
	if errs := a.st.Restore(fs, nil); len(errs) != 0 {
		t.Fatal(errs)
	}
	if len(fs.Regs) != 0 {
		t.Errorf("Registry nicht sauber zurückgesetzt: %v", fs.Regs)
	}
	var removed bool
	for _, c := range fs.Calls {
		if strings.Contains(c, "Remove-NetQosPolicy") {
			removed = true
		}
	}
	if !removed {
		t.Error("QoS-Richtlinie nicht entfernt")
	}
}

func TestEpicManifestDetection(t *testing.T) {
	pd := t.TempDir()
	t.Setenv("ProgramData", pd)
	inst := t.TempDir()
	exe := filepath.Join(inst, "FortniteGame", "Binaries", "Win64", "FortniteClient-Win64-Shipping.exe")
	_ = os.MkdirAll(filepath.Dir(exe), 0o755)
	_ = os.WriteFile(exe, []byte("x"), 0o644)
	md := filepath.Join(pd, "Epic", "EpicGamesLauncher", "Data", "Manifests")
	_ = os.MkdirAll(md, 0o755)
	item, _ := json.Marshal(map[string]string{"AppName": "Fortnite", "InstallLocation": inst})
	_ = os.WriteFile(filepath.Join(md, "a.item"), item, 0o644)
	other, _ := json.Marshal(map[string]string{"AppName": "Other", "InstallLocation": t.TempDir()})
	_ = os.WriteFile(filepath.Join(md, "b.item"), other, 0o644)
	got := epicInstall("Fortnite", `FortniteGame/Binaries/Win64/FortniteClient-Win64-Shipping.exe`)
	if len(got) != 1 || got[0] != exe {
		t.Errorf("Epic-Manifest: %v (erwartet %s)", got, exe)
	}
}

// ---------- Update ----------

func fakeRelease(t *testing.T, tag string, exe []byte, sha string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/repos/"+updateRepo+"/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "body": "Notizen", "assets": []map[string]any{
			{"name": "TeizenBoost.exe", "browser_download_url": srv.URL + "/dl/TeizenBoost.exe", "size": len(exe)},
			{"name": "TeizenBoost.exe.sha256", "browser_download_url": srv.URL + "/dl/TeizenBoost.exe.sha256"},
		}})
	})
	mux.HandleFunc("/dl/TeizenBoost.exe", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(exe) })
	mux.HandleFunc("/dl/TeizenBoost.exe.sha256", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(sha + "  TeizenBoost.exe\n")) })
	srv = httptest.NewServer(mux)
	oldBase, oldAllow := updateAPIBase, allowDownload
	updateAPIBase = srv.URL
	allowDownload = func(u string) bool { return strings.HasPrefix(u, srv.URL+"/dl/") }
	t.Cleanup(func() { srv.Close(); updateAPIBase, allowDownload = oldBase, oldAllow })
	return srv
}

func fakeExe() ([]byte, string) {
	b := append([]byte("MZ"), bytes.Repeat([]byte{7}, 2<<20)...)
	s := sha256sum(b)
	return b, s
}

func TestNewerThan(t *testing.T) {
	cases := []struct {
		r, l string
		want bool
	}{{"v1.2.0", "1.1.0", true}, {"1.1.0", "1.1.0", false}, {"1.0.9", "1.1.0", false}, {"v2.0", "1.9.9", true}, {"v1.10.0", "1.9.0", true}, {"kaputt", "1.0.0", false}}
	for _, c := range cases {
		if got := newerThan(c.r, c.l); got != c.want {
			t.Errorf("newerThan(%q,%q)=%v", c.r, c.l, got)
		}
	}
}

func TestUpdateDownloadOK(t *testing.T) {
	exe, sha := fakeExe()
	fakeRelease(t, "v9.0.0", exe, sha)
	info, err := CheckUpdate(t.Context())
	if err != nil || info == nil || info.Version != "9.0.0" {
		t.Fatalf("check: %v %+v", err, info)
	}
	dest := filepath.Join(t.TempDir(), "new.exe")
	if err := DownloadUpdate(t.Context(), info, dest); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, exe) {
		t.Error("Inhalt stimmt nicht")
	}
}

func TestUpdateUpToDate(t *testing.T) {
	exe, sha := fakeExe()
	fakeRelease(t, "v"+version, exe, sha)
	if info, err := CheckUpdate(t.Context()); err != nil || info != nil {
		t.Errorf("gleiche Version darf kein Update sein: %v %v", info, err)
	}
}

func TestUpdateRejectsBadChecksum(t *testing.T) {
	exe, _ := fakeExe()
	fakeRelease(t, "v9.0.0", exe, strings.Repeat("0", 64))
	info, _ := CheckUpdate(t.Context())
	dest := filepath.Join(t.TempDir(), "new.exe")
	if err := DownloadUpdate(t.Context(), info, dest); err == nil {
		t.Fatal("falsche Prüfsumme muss abgelehnt werden")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Error("Datei darf nicht geschrieben werden")
	}
}

func TestUpdateRejectsNonExe(t *testing.T) {
	b := bytes.Repeat([]byte("A"), 2<<20)
	fakeRelease(t, "v9.0.0", b, sha256sum(b))
	info, _ := CheckUpdate(t.Context())
	if err := DownloadUpdate(t.Context(), info, filepath.Join(t.TempDir(), "x")); err == nil {
		t.Fatal("Datei ohne MZ-Kopf muss abgelehnt werden")
	}
}

func TestUpdateRejectsForeignHost(t *testing.T) {
	exe, sha := fakeExe()
	srv := fakeRelease(t, "v9.0.0", exe, sha)
	allowDownload = func(u string) bool {
		return strings.HasPrefix(u, "https://github.com/"+updateRepo+"/releases/download/")
	}
	_ = srv
	if _, err := CheckUpdate(t.Context()); err == nil {
		t.Fatal("fremde Download-Adresse muss abgelehnt werden")
	}
}

func TestApplyUpdateSwapsFile(t *testing.T) {
	// ApplyUpdate arbeitet mit os.Executable(); hier nur die Rename-Logik prüfen.
	dir := t.TempDir()
	self, nw := filepath.Join(dir, "a.exe"), filepath.Join(dir, "a.exe.new")
	_ = os.WriteFile(self, []byte("alt"), 0o755)
	_ = os.WriteFile(nw, []byte("neu"), 0o755)
	_ = os.Rename(self, self+".old")
	if err := os.Rename(nw, self); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(self); string(b) != "neu" {
		t.Error("Tausch fehlgeschlagen")
	}
}

func sha256sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func killReq(a *App, id int) map[string]any {
	body, _ := json.Marshal(map[string]any{"id": id})
	req := httptest.NewRequest("POST", "/api/kill", bytes.NewReader(body))
	req.Host = a.addr
	req.AddCookie(&http.Cookie{Name: "tb", Value: "tok"})
	req.Header.Set("X-TB", "tok")
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, req)
	var r map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &r)
	return r
}

func stopCalls(fs *fakeSys) int {
	n := 0
	for _, c := range fs.Calls {
		if strings.Contains(c, "Stop-Process") {
			n++
		}
	}
	return n
}

func TestKillProtection(t *testing.T) {
	a, fs, _ := newTestApp(t)
	a.addr = "127.0.0.1:1"
	for _, name := range []string{"explorer", "Svchost", "lsass", "MsMpEng", "TeizenBoost", "FortniteClient-Win64-Shipping", "vgc", ""} {
		fs.ProcName = name
		if r := killReq(a, 1234); r["ok"] == true {
			t.Errorf("%q hätte geschützt sein müssen", name)
		}
	}
	if stopCalls(fs) != 0 {
		t.Error("Stop-Process darf für geschützte Prozesse nie laufen")
	}
	for _, id := range []int{0, 4, -5} {
		if r := killReq(a, id); r["ok"] == true {
			t.Errorf("PID %d darf nie gehen", id)
		}
	}
	fs.ProcName = "Discord"
	if r := killReq(a, 4321); r["ok"] != true {
		t.Errorf("normales Programm sollte gehen: %v", r)
	}
	if stopCalls(fs) != 1 {
		t.Errorf("genau ein Stop-Process erwartet, waren %d", stopCalls(fs))
	}
}

func TestNicTweakRestoresValues(t *testing.T) {
	a, fs, _ := newTestApp(t)
	var tw Tweak
	for _, x := range BuildTweaks(a.st.Cfg, fs) {
		if x.ID == "n_nic" {
			tw = x
		}
	}
	if err := a.st.Apply(fs, "n_nic", tw.Actions); err != nil {
		t.Fatal(err)
	}
	if errs := a.st.Restore(fs, []string{"n_nic"}); len(errs) != 0 {
		t.Fatal(errs)
	}
	var setZero, setBack int
	for _, c := range fs.Calls {
		if strings.Contains(c, "Set-NetAdapterAdvancedProperty") {
			if strings.Contains(c, "-RegistryValue 0 ") {
				setZero++
			} else if strings.Contains(c, "-RegistryValue 1 ") {
				setBack++
			}
		}
	}
	if setZero != 2 || setBack != 2 {
		t.Errorf("erwartet je 2 mal aus und zurück, war %d/%d", setZero, setBack)
	}
}
