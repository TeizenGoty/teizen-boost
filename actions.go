package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

func itoa(i int) string { return strconv.Itoa(i) }

// Action ist ein einzelner, umkehrbarer Eingriff ins System.
// Capture merkt sich den Originalzustand, Do ändert, Undo stellt wieder her.
type Action interface {
	Kind() string
	Describe() []string
	Capture(s Sys) (json.RawMessage, error)
	Do(s Sys) error
	Undo(s Sys, saved json.RawMessage) error
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func psq(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// ---------- Registry ----------

type RegAction struct {
	Root string `json:"root"`
	Path string `json:"path"`
	Name string `json:"name"`
	Val  RegVal `json:"val"`
}

type regSaved struct {
	Existed bool   `json:"existed"`
	Val     RegVal `json:"val"`
}

func (a RegAction) Kind() string { return "reg" }
func (a RegAction) Describe() []string {
	v := a.Val.S
	if a.Val.Kind == "dword" {
		v = fmt.Sprintf("%d", a.Val.D)
	}
	return []string{fmt.Sprintf(`%s\%s  →  %s = %s`, a.Root, a.Path, a.Name, v)}
}
func (a RegAction) Capture(s Sys) (json.RawMessage, error) {
	v, ok, err := s.RegGet(a.Root, a.Path, a.Name)
	if err != nil {
		return nil, err
	}
	return mustJSON(regSaved{ok, v}), nil
}
func (a RegAction) Do(s Sys) error { return s.RegSet(a.Root, a.Path, a.Name, a.Val) }
func (a RegAction) Undo(s Sys, saved json.RawMessage) error {
	var sv regSaved
	if err := json.Unmarshal(saved, &sv); err != nil {
		return err
	}
	if sv.Existed {
		return s.RegSet(a.Root, a.Path, a.Name, sv.Val)
	}
	return s.RegDel(a.Root, a.Path, a.Name)
}

// ---------- Ini-Datei ----------

type KV struct {
	K string `json:"k"`
	V string `json:"v"`
}

type IniAction struct {
	Path    string `json:"path"`
	Section string `json:"section"`
	Lines   []KV   `json:"lines"`
}

type fileSaved struct {
	Existed bool   `json:"existed"`
	Content []byte `json:"content"`
	RO      bool   `json:"ro"`
}

func (a IniAction) Kind() string { return "ini" }
func (a IniAction) Describe() []string {
	out := []string{"Datei: " + a.Path, "[" + a.Section + "]"}
	for _, l := range a.Lines {
		out = append(out, l.K+"="+l.V)
	}
	return out
}
func (a IniAction) Capture(s Sys) (json.RawMessage, error) {
	b, ok, err := s.ReadFile(a.Path)
	if err != nil {
		return nil, err
	}
	sv := fileSaved{Existed: ok, Content: b}
	if ok {
		sv.RO, _ = s.ReadOnly(a.Path)
	}
	return mustJSON(sv), nil
}
func (a IniAction) Do(s Sys) error {
	b, ok, err := s.ReadFile(a.Path)
	if err != nil {
		return err
	}
	if ok {
		if ro, _ := s.ReadOnly(a.Path); ro {
			if err := s.SetReadOnly(a.Path, false); err != nil {
				return err
			}
		}
	}
	return s.WriteFile(a.Path, []byte(mergeIni(string(b), a.Section, a.Lines)))
}
func (a IniAction) Undo(s Sys, saved json.RawMessage) error {
	var sv fileSaved
	if err := json.Unmarshal(saved, &sv); err != nil {
		return err
	}
	if _, ok, _ := s.ReadFile(a.Path); ok {
		_ = s.SetReadOnly(a.Path, false)
	}
	if !sv.Existed {
		return s.Remove(a.Path)
	}
	if err := s.WriteFile(a.Path, sv.Content); err != nil {
		return err
	}
	if sv.RO {
		return s.SetReadOnly(a.Path, true)
	}
	return nil
}

// mergeIni setzt Schlüssel in einer Sektion, ohne den Rest der Datei anzutasten.
func mergeIni(content, section string, kvs []KV) string {
	nl := "\r\n"
	if strings.Contains(content, "\n") && !strings.Contains(content, "\r\n") {
		nl = "\n"
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(content, "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	head := "[" + section + "]"
	start := -1
	for i, l := range lines {
		if strings.EqualFold(strings.TrimSpace(l), head) {
			start = i
			break
		}
	}
	if start < 0 {
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		lines = append(lines, head)
		for _, kv := range kvs {
			lines = append(lines, kv.K+"="+kv.V)
		}
		return strings.Join(lines, nl) + nl
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			end = i
			break
		}
	}
	for _, kv := range kvs {
		found := false
		for i := start + 1; i < end; i++ {
			k := strings.TrimSpace(strings.SplitN(lines[i], "=", 2)[0])
			if strings.EqualFold(k, kv.K) && strings.Contains(lines[i], "=") {
				lines[i] = kv.K + "=" + kv.V
				found = true
				break
			}
		}
		if !found {
			lines = append(lines[:end], append([]string{kv.K + "=" + kv.V}, lines[end:]...)...)
			end++
		}
	}
	return strings.Join(lines, nl) + nl
}

// ---------- Datei sperren (schreibgeschützt) ----------

type LockAction struct {
	Path string `json:"path"`
}

func (a LockAction) Kind() string { return "lock" }
func (a LockAction) Describe() []string {
	return []string{"Datei schreibgeschützt setzen: " + a.Path, "(das Spiel kann deine Einstellungen dann nicht mehr überschreiben)"}
}
func (a LockAction) Capture(s Sys) (json.RawMessage, error) {
	_, ok, err := s.ReadFile(a.Path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("Datei fehlt: %s (Spiel einmal starten und beenden, dann nochmal)", a.Path)
	}
	ro, _ := s.ReadOnly(a.Path)
	return mustJSON(fileSaved{Existed: true, RO: ro}), nil
}
func (a LockAction) Do(s Sys) error { return s.SetReadOnly(a.Path, true) }
func (a LockAction) Undo(s Sys, saved json.RawMessage) error {
	var sv fileSaved
	_ = json.Unmarshal(saved, &sv)
	if _, ok, _ := s.ReadFile(a.Path); !ok {
		return nil
	}
	return s.SetReadOnly(a.Path, sv.RO)
}

// ---------- Energieplan ----------

type PowerPlanAction struct {
	Scheme string `json:"scheme"` // z.B. SCHEME_MIN
}

var guidRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

func (a PowerPlanAction) Kind() string { return "power" }
func (a PowerPlanAction) Describe() []string {
	return []string{"powercfg /setactive " + a.Scheme + "  (Energieplan „Höchstleistung“)"}
}
func (a PowerPlanAction) Capture(s Sys) (json.RawMessage, error) {
	out, err := s.Run("powercfg", "/getactivescheme")
	if err != nil {
		return nil, err
	}
	g := guidRe.FindString(out)
	if g == "" {
		return nil, fmt.Errorf("aktueller Energieplan nicht lesbar")
	}
	return mustJSON(map[string]string{"guid": g}), nil
}
func (a PowerPlanAction) Do(s Sys) error {
	_, err := s.Run("powercfg", "/setactive", a.Scheme)
	return err
}
func (a PowerPlanAction) Undo(s Sys, saved json.RawMessage) error {
	var m map[string]string
	_ = json.Unmarshal(saved, &m)
	if m["guid"] == "" {
		return nil
	}
	_, err := s.Run("powercfg", "/setactive", m["guid"])
	return err
}

// ---------- DNS ----------

type DnsAction struct {
	Servers []string `json:"servers"`
}

type dnsAdapter struct {
	Alias string `json:"alias"`
	NS    string `json:"ns"`
}

const psAdapters = `$r=@(); Get-NetAdapter -Physical | Where-Object Status -eq 'Up' | ForEach-Object { $g=$_.InterfaceGuid; $ns=(Get-ItemProperty "HKLM:\SYSTEM\CurrentControlSet\Services\Tcpip\Parameters\Interfaces\$g" -Name NameServer -ErrorAction SilentlyContinue).NameServer; $r += [pscustomobject]@{alias=$_.Name; ns=[string]$ns} }; ConvertTo-Json -InputObject @($r) -Compress`

func readAdapters(s Sys) ([]dnsAdapter, error) {
	out, err := s.PS(psAdapters)
	if err != nil {
		return nil, fmt.Errorf("Netzwerkkarten nicht lesbar: %v", err)
	}
	var ad []dnsAdapter
	if err := json.Unmarshal([]byte(out), &ad); err != nil {
		return nil, fmt.Errorf("Netzwerkkarten nicht lesbar")
	}
	if len(ad) == 0 {
		return nil, fmt.Errorf("keine aktive Netzwerkkarte gefunden")
	}
	return ad, nil
}

func (a DnsAction) Kind() string { return "dns" }
func (a DnsAction) Describe() []string {
	return []string{"DNS-Server der aktiven Netzwerkkarte(n) setzen: " + strings.Join(a.Servers, ", ")}
}
func (a DnsAction) Capture(s Sys) (json.RawMessage, error) {
	ad, err := readAdapters(s)
	if err != nil {
		return nil, err
	}
	return mustJSON(ad), nil
}
func (a DnsAction) Do(s Sys) error {
	ad, err := readAdapters(s)
	if err != nil {
		return err
	}
	list := make([]string, len(a.Servers))
	for i, v := range a.Servers {
		if !validIP(v) {
			return fmt.Errorf("ungültige DNS-Adresse: %s", v)
		}
		list[i] = psq(v)
	}
	for _, x := range ad {
		_, err := s.PS(fmt.Sprintf("Set-DnsClientServerAddress -InterfaceAlias %s -ServerAddresses %s -ErrorAction Stop; Clear-DnsClientCache",
			psq(x.Alias), strings.Join(list, ",")))
		if err != nil {
			return err
		}
	}
	return nil
}
func (a DnsAction) Undo(s Sys, saved json.RawMessage) error {
	var ad []dnsAdapter
	if err := json.Unmarshal(saved, &ad); err != nil {
		return err
	}
	for _, x := range ad {
		var script string
		if strings.TrimSpace(x.NS) == "" {
			script = fmt.Sprintf("Set-DnsClientServerAddress -InterfaceAlias %s -ResetServerAddresses; Clear-DnsClientCache", psq(x.Alias))
		} else {
			var l []string
			for _, p := range strings.FieldsFunc(x.NS, func(r rune) bool { return r == ',' || r == ' ' }) {
				l = append(l, psq(p))
			}
			script = fmt.Sprintf("Set-DnsClientServerAddress -InterfaceAlias %s -ServerAddresses %s; Clear-DnsClientCache", psq(x.Alias), strings.Join(l, ","))
		}
		if _, err := s.PS(script); err != nil {
			return err
		}
	}
	return nil
}

func validIP(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return false
		}
	}
	return true
}

// ---------- Netzwerkkarte: Energiesparen aus ----------

type AdapterPowerAction struct{}

type adapterState struct {
	Alias string `json:"alias"`
	St    string `json:"st"`
}

const psAdapterPower = `$r=@(); Get-NetAdapter -Physical | Where-Object Status -eq 'Up' | ForEach-Object { $p=Get-NetAdapterPowerManagement -Name $_.Name -ErrorAction SilentlyContinue; if($p){ $r += [pscustomobject]@{alias=$_.Name; st=[string]$p.AllowComputerToTurnOffDevice} } }; ConvertTo-Json -InputObject @($r) -Compress`

func (a AdapterPowerAction) Kind() string { return "adapterpower" }
func (a AdapterPowerAction) Describe() []string {
	return []string{"Netzwerkkarte darf sich nicht mehr zum Energiesparen abschalten (Set-NetAdapterPowerManagement)"}
}
func (a AdapterPowerAction) Capture(s Sys) (json.RawMessage, error) {
	out, err := s.PS(psAdapterPower)
	if err != nil {
		return nil, err
	}
	var st []adapterState
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		return nil, fmt.Errorf("Netzwerkkarten nicht lesbar")
	}
	return mustJSON(st), nil
}
func (a AdapterPowerAction) Do(s Sys) error {
	out, err := s.PS(psAdapterPower)
	if err != nil {
		return err
	}
	var st []adapterState
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		return err
	}
	for _, x := range st {
		if x.St == "Enabled" {
			if _, err := s.PS("Set-NetAdapterPowerManagement -Name " + psq(x.Alias) + " -AllowComputerToTurnOffDevice Disabled -ErrorAction Stop"); err != nil {
				return err
			}
		}
	}
	return nil
}
func (a AdapterPowerAction) Undo(s Sys, saved json.RawMessage) error {
	var st []adapterState
	_ = json.Unmarshal(saved, &st)
	for _, x := range st {
		if x.St == "Enabled" {
			if _, err := s.PS("Set-NetAdapterPowerManagement -Name " + psq(x.Alias) + " -AllowComputerToTurnOffDevice Enabled -ErrorAction SilentlyContinue"); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---------- Netzwerkkarte: Feintuning (Interrupt-Moderation, EEE, LSO) ----------

type AdapterAdvAction struct{}

type advState struct {
	Alias string `json:"alias"`
	KW    string `json:"kw"`
	Val   string `json:"val"`
}

// Standardisierte, sprachunabhängige Treiber-Schlüssel (beginnen mit *).
const psAdvList = `$r=@(); Get-NetAdapter -Physical | Where-Object Status -eq 'Up' | ForEach-Object { $n=$_.Name; foreach($k in @('*InterruptModeration','*EEE','*LsoV2IPv4','*LsoV2IPv6')){ $p=Get-NetAdapterAdvancedProperty -Name $n -RegistryKeyword $k -ErrorAction SilentlyContinue; if($p){ $r += [pscustomobject]@{alias=$n; kw=$k; val=[string]$p.RegistryValue} } } }; ConvertTo-Json -InputObject @($r) -Compress`

var advKW = regexp.MustCompile(`^\*(InterruptModeration|EEE|LsoV2IPv4|LsoV2IPv6)$`)
var digits = regexp.MustCompile(`^\d+$`)

func readAdv(s Sys) ([]advState, error) {
	out, err := s.PS(psAdvList)
	if err != nil {
		return nil, err
	}
	var st []advState
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		return nil, fmt.Errorf("Netzwerkkarten-Einstellungen nicht lesbar")
	}
	return st, nil
}

func setAdv(s Sys, st []advState, toZero bool) error {
	touched := map[string]bool{}
	for _, x := range st {
		if !advKW.MatchString(x.KW) || !digits.MatchString(x.Val) {
			continue
		}
		v := x.Val
		if toZero {
			if x.Val == "0" {
				continue
			}
			v = "0"
		}
		if _, err := s.PS("Set-NetAdapterAdvancedProperty -Name " + psq(x.Alias) + " -RegistryKeyword " + psq(x.KW) + " -RegistryValue " + v + " -NoRestart -ErrorAction Stop"); err != nil {
			return err
		}
		touched[x.Alias] = true
	}
	for alias := range touched {
		// Treiber übernimmt die Werte erst nach einem kurzen Neustart der Karte (2 bis 5 Sekunden ohne Internet).
		if _, err := s.PS("Restart-NetAdapter -Name " + psq(alias) + " -ErrorAction SilentlyContinue"); err != nil {
			return err
		}
	}
	return nil
}

func (a AdapterAdvAction) Kind() string { return "adapteradv" }
func (a AdapterAdvAction) Describe() []string {
	return []string{"Netzwerkkarte: Interrupt-Moderation, Energy-Efficient-Ethernet und Large-Send-Offload auf „aus“ (nur was dein Treiber anbietet)",
		"Die Karte startet dabei kurz neu: 2 bis 5 Sekunden ohne Internet."}
}
func (a AdapterAdvAction) Capture(s Sys) (json.RawMessage, error) {
	st, err := readAdv(s)
	if err != nil {
		return nil, err
	}
	if len(st) == 0 {
		return nil, fmt.Errorf("Dein Netzwerktreiber bietet diese Einstellungen nicht an")
	}
	return mustJSON(st), nil
}
func (a AdapterAdvAction) Do(s Sys) error {
	st, err := readAdv(s)
	if err != nil {
		return err
	}
	return setAdv(s, st, true)
}
func (a AdapterAdvAction) Undo(s Sys, saved json.RawMessage) error {
	var st []advState
	if err := json.Unmarshal(saved, &st); err != nil {
		return err
	}
	return setAdv(s, st, false)
}

// ---------- QoS: Netzwerk-Priorität (DSCP) für ein Spiel ----------

type QosAction struct {
	Name string `json:"name"`
	Exe  string `json:"exe"` // nur Dateiname, z.B. FortniteClient-Win64-Shipping.exe
}

func (a QosAction) Kind() string { return "qos" }
func (a QosAction) Describe() []string {
	return []string{"New-NetQosPolicy " + a.Name + " für " + a.Exe + "  (DSCP 46 = „Sprache/Spiel zuerst“)",
		"Wirkt nur, wenn dein Router diese Markierung beachtet. Schadet sonst nicht."}
}
func (a QosAction) Capture(s Sys) (json.RawMessage, error) { return mustJSON(map[string]string{}), nil }
func (a QosAction) Do(s Sys) error {
	if !safeExe.MatchString(a.Exe) || !safeExe.MatchString(a.Name+".exe") {
		return fmt.Errorf("ungültiger Name")
	}
	_, err := s.PS("Remove-NetQosPolicy -Name " + psq(a.Name) + " -Confirm:$false -ErrorAction SilentlyContinue; " +
		"New-NetQosPolicy -Name " + psq(a.Name) + " -AppPathNameMatchCondition " + psq(a.Exe) + " -DSCPAction 46 -NetworkProfile All -ErrorAction Stop")
	return err
}
func (a QosAction) Undo(s Sys, _ json.RawMessage) error {
	_, err := s.PS("Remove-NetQosPolicy -Name " + psq(a.Name) + " -Confirm:$false -ErrorAction SilentlyContinue")
	return err
}

var safeExe = regexp.MustCompile(`^[A-Za-z0-9._-]+\.exe$`)

// ---------- Serialisierung für das Backup ----------

func decodeAction(kind string, spec json.RawMessage) (Action, error) {
	switch kind {
	case "reg":
		var a RegAction
		return a, json.Unmarshal(spec, &a)
	case "ini":
		var a IniAction
		return a, json.Unmarshal(spec, &a)
	case "lock":
		var a LockAction
		return a, json.Unmarshal(spec, &a)
	case "power":
		var a PowerPlanAction
		return a, json.Unmarshal(spec, &a)
	case "dns":
		var a DnsAction
		return a, json.Unmarshal(spec, &a)
	case "adapterpower":
		var a AdapterPowerAction
		return a, json.Unmarshal(spec, &a)
	case "adapteradv":
		var a AdapterAdvAction
		return a, json.Unmarshal(spec, &a)
	case "qos":
		var a QosAction
		return a, json.Unmarshal(spec, &a)
	}
	return nil, fmt.Errorf("unbekannte Aktion %q", kind)
}
