package main

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"
)

type Bloat struct {
	Idle     ProbeResult `json:"idle"`
	Loaded   ProbeResult `json:"loaded"`
	Delta    float64     `json:"delta"`
	Grade    string      `json:"grade"`
	Advice   string      `json:"advice"`
	Mbit     float64     `json:"mbit"`
	DownErr  string      `json:"downErr,omitempty"`
	TestHost string      `json:"host"`
}

// gradeBloat bewertet, wie stark der Ping steigt, sobald die Leitung ausgelastet ist.
func gradeBloat(delta float64) (string, string) {
	switch {
	case delta < 15:
		return "A", "Sehr gut: Dein Ping bleibt auch unter Last stabil. Hier ist nichts zu tun."
	case delta < 40:
		return "B", "In Ordnung: Unter Last steigt der Ping etwas. Große Downloads oder Streams während des Spielens vermeiden."
	case delta < 100:
		return "C", "Spürbar: Sobald nebenbei etwas lädt, lagt das Spiel. Beste Abhilfe: im Router „QoS“, „Smart Queue“ oder „Gaming Mode“ einschalten und Downloads/Streams während des Spielens pausieren."
	}
	return "D", "Schlecht (Bufferbloat): Dein Router staut Daten und der Ping explodiert unter Last. Router-QoS bzw. Smart Queue einschalten, Downloads pausieren, wenn möglich per LAN-Kabel spielen."
}

// BufferbloatTest misst den Ping einmal im Leerlauf und einmal, während die Leitung ausgelastet wird.
func BufferbloatTest(ctx context.Context, host, dlURL string) Bloat {
	b := Bloat{TestHost: host}
	b.Idle = Probe(ctx, Target{"Leerlauf", host}, 8)

	lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var bytes int64
	start := time.Now()
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for lctx.Err() == nil {
				req, err := http.NewRequestWithContext(lctx, "GET", dlURL, nil)
				if err != nil {
					return
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					mu.Lock()
					b.DownErr = "Download-Test nicht möglich: " + err.Error()
					mu.Unlock()
					return
				}
				buf := make([]byte, 64*1024)
				for {
					n, err := resp.Body.Read(buf)
					mu.Lock()
					bytes += int64(n)
					mu.Unlock()
					if err != nil || lctx.Err() != nil {
						break
					}
				}
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 0))
				resp.Body.Close()
			}
		}()
	}
	time.Sleep(2 * time.Second) // Leitung erst füllen lassen
	b.Loaded = Probe(ctx, Target{"Unter Last", host}, 8)
	cancel()
	wg.Wait()
	mu.Lock()
	secs := time.Since(start).Seconds()
	if secs > 0 {
		b.Mbit = float64(bytes) * 8 / 1e6 / secs
	}
	mu.Unlock()

	if b.DownErr != "" || b.Idle.Err != "" || b.Loaded.Err != "" {
		if b.DownErr == "" {
			b.DownErr = "Das Ziel hat auf Ping nicht geantwortet."
		}
		b.Grade, b.Advice = "?", "Test konnte nicht ausgewertet werden. "+b.DownErr
		return b
	}
	b.Delta = b.Loaded.Avg - b.Idle.Avg
	b.Grade, b.Advice = gradeBloat(b.Delta)
	return b
}
