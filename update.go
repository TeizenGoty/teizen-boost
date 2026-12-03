package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// version wird beim Bauen gesetzt: -ldflags "-X main.version=1.2.0"
var version = "1.2.0"

const updateRepo = "TeizenGoty/teizen-boost"
const assetExe = "TeizenBoost.exe"

// Für Tests austauschbar.
var updateAPIBase = "https://api.github.com"
var allowDownload = func(u string) bool {
	return strings.HasPrefix(u, "https://github.com/"+updateRepo+"/releases/download/")
}

type ghAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

type ghRelease struct {
	Tag    string    `json:"tag_name"`
	Body   string    `json:"body"`
	Assets []ghAsset `json:"assets"`
}

type UpdateInfo struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	ExeURL  string `json:"-"`
	ShaURL  string `json:"-"`
	Size    int64  `json:"size"`
}

// parseVer macht aus „v1.2.3“ die Zahlen [1 2 3].
func parseVer(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(strings.SplitN(p, "-", 2)[0])
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

func newerThan(remote, local string) bool {
	r, l := parseVer(remote), parseVer(local)
	if r == nil || l == nil {
		return false
	}
	for i := 0; i < 3; i++ {
		var a, b int
		if i < len(r) {
			a = r[i]
		}
		if i < len(l) {
			b = l[i]
		}
		if a != b {
			return a > b
		}
	}
	return false
}

func httpGet(ctx context.Context, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "TeizenBoost/"+version)
	req.Header.Set("Accept", "application/vnd.github+json")
	c := &http.Client{Timeout: 5 * time.Minute}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("Datei zu groß")
	}
	return b, nil
}

// CheckUpdate fragt die neueste GitHub-Version ab. Gibt nil zurück, wenn man aktuell ist.
func CheckUpdate(ctx context.Context) (*UpdateInfo, error) {
	b, err := httpGet(ctx, updateAPIBase+"/repos/"+updateRepo+"/releases/latest", 5<<20)
	if err != nil {
		return nil, err
	}
	var rel ghRelease
	if err := json.Unmarshal(b, &rel); err != nil {
		return nil, err
	}
	if !newerThan(rel.Tag, version) {
		return nil, nil
	}
	info := &UpdateInfo{Version: strings.TrimPrefix(rel.Tag, "v"), Notes: rel.Body}
	for _, a := range rel.Assets {
		switch a.Name {
		case assetExe:
			info.ExeURL, info.Size = a.URL, a.Size
		case assetExe + ".sha256":
			info.ShaURL = a.URL
		}
	}
	if info.ExeURL == "" || info.ShaURL == "" {
		return nil, fmt.Errorf("Release %s hat keine passende Datei oder Prüfsumme", rel.Tag)
	}
	for _, u := range []string{info.ExeURL, info.ShaURL} {
		if pu, err := url.Parse(u); err != nil || !allowDownload(u) || (pu.Scheme != "https" && !strings.HasPrefix(updateAPIBase, "http://")) {
			return nil, fmt.Errorf("Download-Adresse nicht erlaubt")
		}
	}
	return info, nil
}

// DownloadUpdate lädt die neue exe nach dest und prüft SHA256 sowie das Windows-Programmformat.
func DownloadUpdate(ctx context.Context, info *UpdateInfo, dest string) error {
	shaTxt, err := httpGet(ctx, info.ShaURL, 4096)
	if err != nil {
		return fmt.Errorf("Prüfsumme: %v", err)
	}
	fields := strings.Fields(string(shaTxt))
	if len(fields) == 0 || len(fields[0]) != 64 {
		return fmt.Errorf("Prüfsumme ungültig")
	}
	want := strings.ToLower(fields[0])
	exe, err := httpGet(ctx, info.ExeURL, 150<<20)
	if err != nil {
		return fmt.Errorf("Download: %v", err)
	}
	sum := sha256.Sum256(exe)
	if hex.EncodeToString(sum[:]) != want {
		return fmt.Errorf("Prüfsumme stimmt nicht. Update wird NICHT installiert")
	}
	if len(exe) < 1<<20 || !bytes.HasPrefix(exe, []byte("MZ")) {
		return fmt.Errorf("Datei ist kein Windows-Programm")
	}
	return os.WriteFile(dest, exe, 0o755)
}

// ApplyUpdate ersetzt die laufende exe (umbenennen geht auch bei laufendem Programm) und startet die neue.
func ApplyUpdate(newPath string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	old := self + ".old"
	_ = os.Remove(old)
	if err := os.Rename(self, old); err != nil {
		return err
	}
	if err := os.Rename(newPath, self); err != nil {
		_ = os.Rename(old, self) // zurückrollen
		return err
	}
	return relaunch(self)
}

func relaunch(exe string) error {
	c := exec.Command(exe)
	c.Dir = filepath.Dir(exe)
	return hiddenCmd(c).Start()
}

func cleanupOld() {
	if self, err := os.Executable(); err == nil {
		_ = os.Remove(self + ".old")
	}
}

// RunUpdate prüft, lädt, ersetzt und startet neu. Gibt zurück, ob neu gestartet wird.
func RunUpdate(ctx context.Context) (bool, *UpdateInfo, error) {
	info, err := CheckUpdate(ctx)
	if err != nil || info == nil {
		return false, nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return false, info, err
	}
	tmp := self + ".new"
	if err := DownloadUpdate(ctx, info, tmp); err != nil {
		_ = os.Remove(tmp)
		return false, info, err
	}
	if err := ApplyUpdate(tmp); err != nil {
		_ = os.Remove(tmp)
		return false, info, err
	}
	return true, info, nil
}
