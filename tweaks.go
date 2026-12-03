package main

import (
	"path/filepath"
	"strings"
)

type Tweak struct {
	ID          string
	Group       string // retrac | games | network
	Title       string
	Desc        string
	Impact      string // hoch | mittel | gering
	Reboot      bool
	Unavailable string
	Recommended bool
	Actions     []Action
}

func exeName(p string) string { return strings.ToLower(filepath.Base(strings.ReplaceAll(p, `\`, "/"))) }

const (
	mmcss  = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile`
	mmGame = mmcss + `\Tasks\Games`
	ifeo   = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Image File Execution Options`
	layers = `Software\Microsoft\Windows NT\CurrentVersion\AppCompatFlags\Layers`
)

func perAppTweaks(prefix, group, name, exe string) []Tweak {
	missing := ""
	if exe == "" {
		missing = "Zuerst oben den Pfad zur " + name + "-exe setzen (Knopf „Durchsuchen“)."
	}
	return []Tweak{
		{ID: prefix + "_fso", Group: group, Title: "Vollbild-Optimierung für " + name + " aus", Impact: "mittel", Recommended: true, Unavailable: missing,
			Desc:    "Das ist dasselbe wie in den Windows-Eigenschaften der exe unter „Kompatibilität“. Keine Spieldatei wird verändert.",
			Actions: []Action{RegAction{"HKCU", layers, exe, SZ("~ DISABLEDXMAXIMIZEDWINDOWEDMODE")}}},
		{ID: prefix + "_gpu", Group: group, Title: name + " immer mit der starken Grafikkarte", Impact: "mittel", Recommended: true, Unavailable: missing,
			Desc:    "Das ist dasselbe wie Windows-Einstellungen → Grafik → App → Höchstleistung. Wichtig bei Laptops oder zwei Grafikkarten.",
			Actions: []Action{RegAction{"HKCU", `Software\Microsoft\DirectX\UserGpuPreferences`, exe, SZ("GpuPreference=2;")}}},
		qosTweak(prefix, group, name, exe),
	}
}

func qosTweak(prefix, group, name, exe string) Tweak {
	t := Tweak{ID: prefix + "_qos", Group: group, Title: "Netzwerk-Priorität für " + name, Impact: "gering",
		Desc: "Markiert die Spiel-Pakete mit hoher Priorität (DSCP 46). Hilft nur, wenn dein Router solche Markierungen beachtet (QoS/Smart Queue). Schadet sonst nicht."}
	if exe == "" {
		t.Unavailable = "Zuerst oben den Pfad zur " + name + "-exe setzen (Knopf „Durchsuchen“)."
		return t
	}
	base := exeName(exe)
	t.Actions = []Action{QosAction{Name: "TeizenBoost-" + strings.TrimSuffix(base, ".exe") + "-" + prefix, Exe: base}}
	return t
}

func cpuName(s Sys) string {
	v, ok, _ := s.RegGet("HKLM", `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString")
	if ok {
		return strings.TrimSpace(v.S)
	}
	return ""
}

// BuildTweaks baut die Liste. Nur echte, messbare oder zumindest harmlose Eingriffe.
// Bewusst NICHT dabei: bcdedit-Timer-Tweaks, Dienste abschalten, Nagle/TcpAckFrequency
// (wirkt nicht auf UDP-Spiele), Registry-Placebos.
func BuildTweaks(cfg Config, s Sys) []Tweak {
	cpu := cpuName(s)
	x3d := strings.Contains(strings.ToUpper(cpu), "X3D")

	exe := cfg.RetracExe
	exeMissing := ""
	if exe == "" {
		exeMissing = "Zuerst oben den Pfad zur Retrac-Spiel-exe setzen (Knopf „Automatisch suchen“)."
	}
	gus := filepath.Join(cfg.ConfigDir, "GameUserSettings.ini")
	eng := filepath.Join(cfg.ConfigDir, "Engine.ini")
	fgus := "/Script/FortniteGame.FortGameUserSettings"

	var t []Tweak

	// ---------- Retrac ----------
	t = append(t,
		Tweak{ID: "r_fps", Group: "retrac", Title: "FPS-Limit und VSync aus", Impact: "hoch", Recommended: true,
			Desc: "Schreibt FrameRateLimit=0 und VSync aus in die Spiel-Einstellungsdatei. Alte Datei wird gesichert.",
			Actions: []Action{IniAction{Path: gus, Section: fgus, Lines: []KV{
				{"FrameRateLimit", "0.000000"}, {"bUseVSync", "False"}, {"bMotionBlur", "False"}}}}},
		Tweak{ID: "r_post", Group: "retrac", Title: "Weniger Nachbearbeitung", Impact: "mittel", Recommended: true,
			Desc: "Bewegungsunschärfe, Tiefenunschärfe, Linsenreflexe und Farbsäume aus (Engine.ini). Auf manchen OG-Builds ignoriert das Spiel einzelne Zeilen.",
			Actions: []Action{IniAction{Path: eng, Section: "SystemSettings", Lines: []KV{
				{"r.MotionBlurQuality", "0"}, {"r.DepthOfFieldQuality", "0"},
				{"r.LensFlareQuality", "0"}, {"r.SceneColorFringeQuality", "0"}}}}},
		Tweak{ID: "r_lock", Group: "retrac", Title: "Einstellungen sperren", Impact: "gering",
			Desc:    "Setzt GameUserSettings.ini auf schreibgeschützt, damit das Spiel deine Werte nicht zurücksetzt. Danach keine Grafik-Einstellungen im Spiel ändern. Datei muss existieren (Spiel einmal starten).",
			Actions: []Action{LockAction{Path: gus}}},
		Tweak{ID: "r_fso", Group: "retrac", Title: "Vollbild-Optimierung für Retrac aus", Impact: "mittel", Recommended: true, Unavailable: exeMissing,
			Desc:    "Echtes exklusives Vollbild für die Retrac-exe (Windows-Kompatibilitätsflag, keine Spieldatei wird verändert).",
			Actions: []Action{RegAction{"HKCU", layers, exe, SZ("~ DISABLEDXMAXIMIZEDWINDOWEDMODE")}}},
		Tweak{ID: "r_gpu", Group: "retrac", Title: "Retrac immer mit der starken Grafikkarte", Impact: "mittel", Recommended: true, Unavailable: exeMissing,
			Desc:    "Windows-Grafikeinstellung „Höchstleistung“ für die Retrac-exe. Wichtig bei Laptops oder wenn eine zweite Grafik im PC steckt.",
			Actions: []Action{RegAction{"HKCU", `Software\Microsoft\DirectX\UserGpuPreferences`, exe, SZ("GpuPreference=2;")}}},
		qosTweak("r", "retrac", "Retrac", exe),
		Tweak{ID: "r_prio", Group: "retrac", Title: "Retrac mit hoher CPU-Priorität starten", Impact: "gering", Unavailable: exeMissing,
			Desc:    "Windows startet die exe automatisch mit hoher Priorität (PerfOptions). Nutzt einen normalen Windows-Mechanismus, greift nicht ins Spiel ein.",
			Actions: []Action{RegAction{"HKLM", ifeo + `\` + exeName(exe) + `\PerfOptions`, "CpuPriorityClass", DW(3)}}},
	)

	// ---------- Offizielles Fortnite und Valorant ----------
	// Bewusst nur Windows-Einstellungen, die es auch in den normalen Windows-Menüs gibt.
	// Keine Änderungen an Spieldateien, keine Engine.ini, keine Prozess-Priorität:
	// Fortnite (Easy Anti-Cheat) und Valorant (Vanguard) sind dort empfindlich.
	t = append(t, perAppTweaks("f", "fortnite", "Fortnite", cfg.FortniteExe)...)
	t = append(t, perAppTweaks("v", "valorant", "Valorant", cfg.ValorantExe)...)

	// ---------- Alle Spiele ----------
	plan := Tweak{ID: "g_power", Group: "games", Title: "Energieplan Höchstleistung", Impact: "mittel", Recommended: !x3d,
		Desc:    "Wechselt auf den Höchstleistungs-Plan. Alter Plan wird gemerkt.",
		Actions: []Action{PowerPlanAction{Scheme: "SCHEME_MIN"}}}
	if x3d {
		plan.Unavailable = "AMD-X3D-Prozessor erkannt (" + cpu + "): Hier ist der normale Plan „Ausbalanciert“ besser."
	}
	t = append(t, plan,
		Tweak{ID: "g_gamemode", Group: "games", Title: "Windows-Spielmodus an", Impact: "gering", Recommended: true,
			Desc: "Windows priorisiert das Spiel und pausiert Updates während du spielst.",
			Actions: []Action{
				RegAction{"HKCU", `Software\Microsoft\GameBar`, "AutoGameModeEnabled", DW(1)},
				RegAction{"HKCU", `Software\Microsoft\GameBar`, "AllowAutoGameMode", DW(1)}}},
		Tweak{ID: "g_dvr", Group: "games", Title: "Xbox Game Bar Aufnahme im Hintergrund aus", Impact: "mittel", Recommended: true,
			Desc: "Verhindert, dass Windows im Hintergrund mitfilmt und dabei FPS kostet.",
			Actions: []Action{
				RegAction{"HKCU", `System\GameConfigStore`, "GameDVR_Enabled", DW(0)},
				RegAction{"HKCU", `Software\Microsoft\Windows\CurrentVersion\GameDVR`, "AppCaptureEnabled", DW(0)}}},
		Tweak{ID: "g_mouse", Group: "games", Title: "Mausbeschleunigung aus", Impact: "mittel", Recommended: true,
			Desc: "Gleiche Handbewegung = gleiche Zielbewegung. Kein FPS-Gewinn, aber konstanteres Zielen.",
			Actions: []Action{
				RegAction{"HKCU", `Control Panel\Mouse`, "MouseSpeed", SZ("0")},
				RegAction{"HKCU", `Control Panel\Mouse`, "MouseThreshold1", SZ("0")},
				RegAction{"HKCU", `Control Panel\Mouse`, "MouseThreshold2", SZ("0")}}},
		Tweak{ID: "g_hags", Group: "games", Title: "Hardware-beschleunigte GPU-Planung", Impact: "gering", Reboot: true,
			Desc:    "Windows-Funktion für neuere Grafikkarten. Neustart nötig. Wirkt je nach System unterschiedlich, deshalb nicht vorausgewählt.",
			Actions: []Action{RegAction{"HKLM", `SYSTEM\CurrentControlSet\Control\GraphicsDrivers`, "HwSchMode", DW(2)}}},
		Tweak{ID: "g_bgapps", Group: "games", Title: "Apps im Hintergrund aus", Impact: "gering",
			Desc: "Windows-Store-Apps laufen nicht mehr im Hintergrund (weniger CPU, Netzwerk und RAM). Benachrichtigungen mancher Apps (Mail, Wetter) kommen dann nur noch, wenn die App offen ist.",
			Actions: []Action{
				RegAction{"HKCU", `Software\Microsoft\Windows\CurrentVersion\BackgroundAccessApplications`, "GlobalUserDisabled", DW(1)},
				RegAction{"HKCU", `Software\Microsoft\Windows\CurrentVersion\Search`, "BackgroundAppGlobalToggle", DW(0)}}},
		Tweak{ID: "g_pthrottle", Group: "games", Title: "Windows-Energiedrosselung der CPU aus", Impact: "mittel",
			Desc:    "Windows drosselt Programme im Hintergrund, um Strom zu sparen. Das schaltet es aus. Hauptsächlich bei Laptops spürbar, frisst dort aber mehr Akku. Bei normalen PCs kaum ein Unterschied.",
			Actions: []Action{RegAction{"HKLM", `SYSTEM\CurrentControlSet\Control\Power\PowerThrottling`, "PowerThrottlingOff", DW(1)}}},
		Tweak{ID: "g_prisep", Group: "games", Title: "Vordergrund-Programm bekommt mehr CPU-Zeit", Impact: "gering", Reboot: true,
			Desc: "Stellt Windows so ein, dass das Programm im Vordergrund (dein Spiel) längere und bevorzugte CPU-Zeitscheiben bekommt. Wirkt nach einem Neustart.",
			Actions: []Action{RegAction{"HKLM", `SYSTEM\CurrentControlSet\Control\PriorityControl`, "Win32PrioritySeparation", DW(38)}}},
		Tweak{ID: "g_timer", Group: "games", Title: "Präzisere Windows-Zeitgeber für Spiele", Impact: "gering", Reboot: true,
			Desc: "Erlaubt Programmen, die hohe Zeitgenauigkeit anfordern, diese auch zu bekommen (kann Ruckler und Eingabeverzögerung leicht senken, braucht etwas mehr Strom). Wirkt nach einem Neustart, nur ab Windows 10 2004.",
			Actions: []Action{RegAction{"HKLM", `SYSTEM\CurrentControlSet\Control\Session Manager\kernel`, "GlobalTimerResolutionRequests", DW(1)}}},
		Tweak{ID: "g_transp", Group: "games", Title: "Transparenz-Effekte von Windows aus", Impact: "gering",
			Desc: "Schaltet die durchscheinenden Fenster- und Taskleisten-Effekte aus. Spart etwas GPU-Leistung, vor allem bei schwachen Grafikkarten.",
			Actions: []Action{RegAction{"HKCU", `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, "EnableTransparency", DW(0)}}},
		Tweak{ID: "g_mmcss", Group: "games", Title: "Spiele-Priorität im Windows-Multimedia-System", Impact: "gering", Recommended: true,
			Desc: "Gibt Spielen im Multimedia-Scheduler hohe Priorität (GPU 8, Priorität 6, Scheduling „High“).",
			Actions: []Action{
				RegAction{"HKLM", mmGame, "GPU Priority", DW(8)},
				RegAction{"HKLM", mmGame, "Priority", DW(6)},
				RegAction{"HKLM", mmGame, "Scheduling Category", SZ("High")},
				RegAction{"HKLM", mmGame, "SFIO Priority", SZ("High")}}},
	)

	// ---------- Netzwerk ----------
	t = append(t,
		Tweak{ID: "n_throttle", Group: "network", Title: "Netzwerk-Drosselung für Multimedia aus", Impact: "gering", Recommended: true,
			Desc: "Windows bremst Netzwerkverkehr neben Multimedia-Programmen leicht. Das schaltet es ab (NetworkThrottlingIndex).",
			Actions: []Action{
				RegAction{"HKLM", mmcss, "NetworkThrottlingIndex", DW(0xffffffff)},
				RegAction{"HKLM", mmcss, "SystemResponsiveness", DW(0)}}},
		Tweak{ID: "n_deliveryopt", Group: "network", Title: "Windows lädt Updates nicht mehr an andere hoch", Impact: "mittel", Recommended: true,
			Desc:    "Die „Übermittlungsoptimierung“ von Windows kann im Hintergrund Updates an fremde PCs senden und frisst deine Upload-Leitung. Das schaltet den Upload-Teil ab. Normale Updates laufen weiter.",
			Actions: []Action{RegAction{"HKLM", `SOFTWARE\Policies\Microsoft\Windows\DeliveryOptimization`, "DODownloadMode", DW(0)}}},
		Tweak{ID: "n_nic", Group: "network", Title: "Netzwerkkarte: Feintuning gegen Ping-Schwankungen", Impact: "mittel",
			Desc:    "Schaltet Interrupt-Moderation, Energy-Efficient-Ethernet und Large-Send-Offload der Karte aus. Das kann die Schwankung (Jitter) senken. Nicht vorausgewählt, weil die Karte dabei kurz neu startet (2 bis 5 Sekunden kein Internet). Nur was dein Treiber anbietet, wird geändert.",
			Actions: []Action{AdapterAdvAction{}}},
		Tweak{ID: "n_adapter", Group: "network", Title: "Netzwerkkarte darf nicht einschlafen", Impact: "mittel", Recommended: true,
			Desc:    "Verhindert, dass Windows die Netzwerkkarte zum Stromsparen abschaltet. Hilft gegen Ping-Spitzen.",
			Actions: []Action{AdapterPowerAction{}}},
	)
	return t
}
