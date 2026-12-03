# Teizen Boost

FPS- und Netzwerk-Tweaker für Windows 10/11, mit Schwerpunkt Retrac.

- Doppelklick auf TeizenBoost.exe, UAC mit „Ja“ bestätigen. Das Programm öffnet eine lokale Seite im Browser.
- Jede Änderung hat eine Vorschau. Vorher wird der Originalzustand in %LOCALAPPDATA%\TeizenBoost\backup.json gesichert.
- „Alles zurücksetzen“ stellt genau diese Werte wieder her.
- Keine Telemetrie. Nur 127.0.0.1 und die Ping-Ziele, die in der Oberfläche stehen.

Bauen (auf jedem System mit Go):
    GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui -s -w" -o TeizenBoost.exe .
Tests (Demo-Backend, ohne Windows):
    go test ./...

Nicht enthalten, weil Placebo oder riskant: bcdedit-Timer, Dienste abschalten, Nagle/TcpAckFrequency.
Kein ExitLag-Ersatz: Der Server-Finder misst nur. Umleiten über Relay-Server geht damit nicht.
