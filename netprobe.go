package main

import (
	"context"
	"math"
	"net"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Offizielle Ping-Adressen der Fortnite-Regionen (Epic Games Hilfe).
var epicRegions = []Target{
	{"Europa", "ping-eu.ds.on.epicgames.com"},
	{"NA-Ost", "ping-nae.ds.on.epicgames.com"},
	{"NA-Zentral", "ping-nac.ds.on.epicgames.com"},
	{"NA-West", "ping-naw.ds.on.epicgames.com"},
	{"Brasilien", "ping-br.ds.on.epicgames.com"},
	{"Ozeanien", "ping-oce.ds.on.epicgames.com"},
	{"Asien", "ping-asia.ds.on.epicgames.com"},
	{"Mittlerer Osten", "ping-me.ds.on.epicgames.com"},
}

// Valorant-Adressen aus einem Esports.net-Artikel. NICHT von Riot bestätigt, es sind reine Ping-Ziele.
var valorantRegions = []Target{
	{"Europa", "162.249.72.1"},
	{"Nordamerika", "192.207.0.1"},
	{"Asien-Pazifik", "43.229.65.1"},
	{"Singapur", "151.106.248.1"},
	{"Korea", "103.219.128.1"},
	{"Brasilien", "45.7.37.1"},
	{"LatAm (Chile)", "151.106.249.1"},
	{"Bahrain", "99.83.199.240"},
	{"Mumbai", "75.2.66.166"},
}

type ProbeResult struct {
	Name   string  `json:"name"`
	Host   string  `json:"host"`
	Method string  `json:"method"`
	Sent   int     `json:"sent"`
	Recv   int     `json:"recv"`
	Avg    float64 `json:"avg"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	Jitter float64 `json:"jitter"`
	Loss   float64 `json:"loss"` // Prozent
	Score  float64 `json:"score"`
	Err    string  `json:"err,omitempty"`
}

var timeRe = regexp.MustCompile(`(?i)(?:time|zeit)\s*([=<])\s*(\d+(?:[.,]\d+)?)\s*ms`)

// parsePing liest die Antwortzeiten aus der Ausgabe von ping (Deutsch und Englisch).
func parsePing(out string) []float64 {
	var v []float64
	for _, m := range timeRe.FindAllStringSubmatch(out, -1) {
		f, err := strconv.ParseFloat(strings.Replace(m[2], ",", ".", 1), 64)
		if err != nil {
			continue
		}
		if m[1] == "<" {
			f = 0.5
		}
		v = append(v, f)
	}
	return v
}

func summarize(r *ProbeResult, samples []float64) {
	r.Recv = len(samples)
	if r.Sent > 0 {
		r.Loss = 100 * float64(r.Sent-r.Recv) / float64(r.Sent)
	}
	if len(samples) == 0 {
		r.Err = "keine Antwort"
		r.Score = math.MaxFloat32
		return
	}
	r.Min, r.Max = samples[0], samples[0]
	sum := 0.0
	for _, x := range samples {
		sum += x
		r.Min = math.Min(r.Min, x)
		r.Max = math.Max(r.Max, x)
	}
	r.Avg = sum / float64(len(samples))
	if len(samples) > 1 {
		d := 0.0
		for i := 1; i < len(samples); i++ {
			d += math.Abs(samples[i] - samples[i-1])
		}
		r.Jitter = d / float64(len(samples)-1)
	}
	// Bewertung: niedrig ist gut. Schwankung und Verlust zählen mit, weil sie sich im Spiel schlimmer anfühlen als ein paar ms mehr.
	r.Score = r.Avg + 2*r.Jitter + 5*r.Loss
}

func Probe(ctx context.Context, t Target, count int) ProbeResult {
	r := ProbeResult{Name: t.Name, Host: t.Host, Sent: count, Method: "ping"}
	if t.Host == "" || strings.ContainsAny(t.Host, " /\\;&|`$\"'") || strings.HasPrefix(t.Host, "-") {
		r.Err = "ungültige Adresse"
		r.Score = math.MaxFloat32
		return r
	}
	name, args := pingArgs(t.Host, count)
	cctx, cancel := context.WithTimeout(ctx, time.Duration(count)*1500*time.Millisecond+2*time.Second)
	defer cancel()
	out, _ := hiddenCmd(exec.CommandContext(cctx, name, args...)).CombinedOutput()
	samples := parsePing(string(out))
	if len(samples) == 0 {
		// Manche Server blocken Ping. Dann messen wir den TCP-Verbindungsaufbau.
		samples = tcpSamples(ctx, t.Host, count)
		r.Method = "tcp"
	}
	summarize(&r, samples)
	return r
}

func tcpSamples(ctx context.Context, host string, count int) []float64 {
	var out []float64
	d := net.Dialer{Timeout: time.Second}
	for i := 0; i < count; i++ {
		for _, port := range []string{"443", "80"} {
			st := time.Now()
			c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
			if err == nil {
				out = append(out, float64(time.Since(st).Microseconds())/1000)
				c.Close()
				break
			}
		}
		select {
		case <-ctx.Done():
			return out
		case <-time.After(120 * time.Millisecond):
		}
	}
	return out
}

// ProbeAll misst alle Ziele (maximal 4 gleichzeitig) und sortiert: bestes zuerst.
func ProbeAll(ctx context.Context, ts []Target, count int) []ProbeResult {
	res := make([]ProbeResult, len(ts))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, t := range ts {
		wg.Add(1)
		go func(i int, t Target) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res[i] = Probe(ctx, t, count)
		}(i, t)
	}
	wg.Wait()
	sort.SliceStable(res, func(a, b int) bool { return res[a].Score < res[b].Score })
	return res
}

// ---------- DNS-Vergleich ----------

type DNSServer struct {
	Name string `json:"name"`
	IP   string `json:"ip"`
	IP2  string `json:"ip2"`
}

var dnsCandidates = []DNSServer{
	{"Cloudflare", "1.1.1.1", "1.0.0.1"},
	{"Google", "8.8.8.8", "8.8.4.4"},
	{"Quad9", "9.9.9.9", "149.112.112.112"},
	{"OpenDNS", "208.67.222.222", "208.67.220.220"},
}

type DNSResult struct {
	DNSServer
	Avg float64 `json:"avg"`
	Err string  `json:"err,omitempty"`
}

func benchDNS(ctx context.Context, s DNSServer) DNSResult {
	r := DNSResult{DNSServer: s}
	res := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 1500 * time.Millisecond}
		return d.DialContext(ctx, "udp", net.JoinHostPort(s.IP, "53"))
	}}
	names := []string{"epicgames.com", "www.google.com", "cloudflare.com", "microsoft.com"}
	var times []float64
	for round := 0; round < 3; round++ {
		for _, n := range names {
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			st := time.Now()
			_, err := res.LookupHost(c, n)
			cancel()
			if err != nil {
				continue
			}
			if round > 0 { // erste Runde wärmt nur den Cache des Servers auf
				times = append(times, float64(time.Since(st).Microseconds())/1000)
			}
		}
	}
	if len(times) == 0 {
		r.Err = "keine Antwort"
		r.Avg = math.MaxFloat32
		return r
	}
	sort.Float64s(times)
	r.Avg = times[len(times)/2] // Median
	return r
}

func BenchDNSAll(ctx context.Context) []DNSResult {
	out := make([]DNSResult, len(dnsCandidates))
	var wg sync.WaitGroup
	// nacheinander messen, damit sich die Messungen nicht gegenseitig stören
	for i, s := range dnsCandidates {
		wg.Add(1)
		go func(i int, s DNSServer) { defer wg.Done(); out[i] = benchDNS(ctx, s) }(i, s)
		wg.Wait()
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Avg < out[b].Avg })
	return out
}
