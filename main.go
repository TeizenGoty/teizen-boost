package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

func fatal(msg string) {
	log.Println("FEHLER:", msg)
	showMsg("Teizen Boost – Fehler", msg+"\n\nDetails stehen in:\n"+filepath.Join(dataDir(), "teizenboost.log"), true)
	os.Exit(1)
}

func main() {
	_ = os.MkdirAll(dataDir(), 0o755)
	if f, err := os.OpenFile(filepath.Join(dataDir(), "teizenboost.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		log.SetOutput(f)
	}
	defer func() {
		if r := recover(); r != nil {
			fatal(fmt.Sprintf("Unerwarteter Fehler: %v", r))
		}
	}()

	cleanupOld()
	sys := newSys()
	log.Println("Version", version, "Start, Admin:", sys.IsAdmin())
	// Ohne Administratorrechte können die Tweaks nichts schreiben: mit UAC-Abfrage neu starten.
	if !demoMode() && !sys.IsAdmin() {
		if relaunchAsAdmin() {
			return
		}
		showMsg("Teizen Boost", "Ohne Administratorrechte kann Teizen Boost nichts ändern.\nDu kannst Messungen (Server-Finder) trotzdem nutzen.\n\nFür die Tweaks: Rechtsklick auf die exe → „Als Administrator ausführen“.", true)
	}
	st, err := OpenStore(dataDir())
	if err != nil {
		fatal("Datenordner nicht nutzbar: " + err.Error())
	}
	// Beim ersten Start aus einem beliebigen Ordner: in %LOCALAPPDATA% installieren und von dort starten.
	if !demoMode() && os.Getenv("TB_NO_INSTALL") == "" {
		if started, err := selfInstall(); err != nil {
			log.Println("Installation nicht möglich, starte direkt:", err)
		} else if started {
			return
		}
	}
	// Automatisch aktualisieren, bevor das Fenster aufgeht. Fehler (z. B. kein Internet) stören nicht.
	if st.Cfg.AutoUpdate && os.Getenv("TB_NO_UPDATE") == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		restarting, info, err := RunUpdate(ctx)
		cancel()
		if err != nil {
			log.Println("Update-Prüfung:", err)
		} else if restarting {
			log.Println("aktualisiert auf", info.Version, "– starte neu")
			return
		}
	}
	app := &App{sys: sys, st: st, token: newToken()}
	app.autoFillPaths()
	url, err := serve(app)
	if err != nil {
		fatal("Lokaler Server konnte nicht starten: " + err.Error())
	}
	log.Println("läuft:", url)
	if os.Getenv("TB_NO_BROWSER") == "" {
		openBrowser(url)
	}
	runUntilClosed(app, url)
}

// runUntilClosed hält das Programm am Laufen, solange die Seite offen ist.
// Die Seite meldet sich alle paar Sekunden. Beim Schließen schickt sie „bye“.
// Ein Neuladen (F5) schickt auch „bye“, aber gleich danach wieder ein Lebenszeichen, dann bleibt alles an.
func runUntilClosed(app *App, url string) {
	start := time.Now()
	warned := false
	for {
		time.Sleep(time.Second)
		now := time.Now().UnixNano()
		last, bye := app.lastBeat.Load(), app.byeAt.Load()
		if bye != 0 && last < bye && now-bye > int64(6*time.Second) {
			log.Println("Seite geschlossen, beende")
			return
		}
		// Hintergrund-Tabs melden sich manchmal nur selten: erst nach 3 Minuten Stille beenden.
		if last != 0 && now-last > int64(3*time.Minute) {
			log.Println("keine Lebenszeichen mehr, beende")
			return
		}
		if last == 0 && !warned && time.Since(start) > 25*time.Second {
			warned = true
			go showMsg("Teizen Boost", "Die Seite hat sich nicht geöffnet.\n\nÖffne diese Adresse in deinem Browser:\n\n"+url, true)
		}
	}
}
