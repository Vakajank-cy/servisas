package main

// "My apps": finds Vakaris' apps on this computer, compares them with the newest versions in the App Store
// and repairs them step by step, so reinstalling is the last thing to try, not the first.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Installed is an app found on this computer.
type Installed struct {
	ID        string   `json:"id"` // App Store id when known
	Name      string   `json:"name"`
	Version   string   `json:"version"`
	Latest    string   `json:"latest"`
	Dir       string   `json:"dir"`
	Exe       string   `json:"exe"`
	Data      []string `json:"data"` // settings and cache folders
	Uninstall string   `json:"-"`
	Kind      string   `json:"kind"` // installed, portable, app (Mac), appimage
	Running   bool     `json:"running"`
	Problems  []string `json:"problems"`
	Backups   []string `json:"backups"`
}

type storeApp struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Was       string `json:"was"` // the name it had before
	Repo      string `json:"repo"`
	Version   string `json:"version"`
	Release   string `json:"release"`
	Downloads []struct {
		OS    string `json:"os"`
		Label string `json:"label"`
		Name  string `json:"name"`
		URL   string `json:"url"`
		Size  int64  `json:"size"`
	} `json:"downloads"`
}

var (
	storeMu    sync.Mutex
	storeCache []storeApp
	storeAt    time.Time
)

// storeApps is the App Store list (cached for 30 minutes, and on disk for when there is no internet).
func storeApps() []storeApp {
	storeMu.Lock()
	defer storeMu.Unlock()
	if storeCache != nil && time.Since(storeAt) < 30*time.Minute {
		return storeCache
	}
	cache := filepath.Join(dataDir(), "store.json")
	var body []byte
	c := &http.Client{Timeout: 15 * time.Second}
	if r, err := c.Get(storeURL); err == nil {
		if r.StatusCode == 200 {
			body, _ = io.ReadAll(io.LimitReader(r.Body, 4<<20))
			os.WriteFile(cache, body, 0o644)
		}
		r.Body.Close()
	}
	if body == nil {
		body, _ = os.ReadFile(cache)
	}
	var d struct{ Apps []storeApp }
	json.Unmarshal(body, &d)
	if len(d.Apps) > 0 {
		storeCache, storeAt = d.Apps, time.Now()
	}
	return storeCache
}

var nonWord = regexp.MustCompile(`[^a-z0-9]+`)

func norm(s string) string { return nonWord.ReplaceAllString(strings.ToLower(s), "") }

func matchStore(name, exe string) *storeApp {
	n, e := norm(name), norm(strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe)))
	for _, a := range storeApps() {
		an := norm(a.Name)
		was := norm(a.Was)
		if was != "" && (was == n || was == e) {
			a := a
			return &a
		}
		if an != "" && (an == n || an == e || norm(a.ID) == n || norm(a.ID) == e || norm(a.Repo) == e) {
			a := a
			return &a
		}
	}
	return nil
}

// myApps lists the apps with their problems.
func myApps() []Installed {
	list := installedApps()
	running := runningExes()
	for i := range list {
		a := &list[i]
		if s := matchStore(a.Name, a.Exe); s != nil {
			a.ID, a.Latest = s.ID, s.Version
		}
		if a.Exe != "" {
			a.Running = running[strings.ToLower(filepath.Base(a.Exe))]
		}
		a.Data = appDataDirs(a.Name, a.Exe)
		a.Problems = checkApp(*a)
		a.Backups = backupsOf(a.Data)
	}
	return list
}

// checkApp looks for the usual reasons an app does not start.
func checkApp(a Installed) []string {
	var p []string
	if a.Exe != "" {
		st, err := os.Stat(a.Exe)
		switch {
		case err != nil:
			p = append(p, "missing")
		case st.Size() < 1024:
			p = append(p, "damaged")
		default:
			if f, err := os.Open(a.Exe); err != nil {
				p = append(p, "locked")
			} else {
				head := make([]byte, 2)
				io.ReadFull(f, head)
				f.Close()
				if isWindows && string(head) != "MZ" {
					p = append(p, "damaged")
				}
			}
		}
	}
	if len(stuckFiles(a)) > 0 {
		p = append(p, "stuck")
	}
	if a.Latest != "" && a.Version != "" && versionNewer(a.Latest, a.Version) {
		p = append(p, "old")
	}
	for _, d := range a.Data {
		if sizeOf(cacheDirs(d)) > 300<<20 {
			p = append(p, "bigcache")
			break
		}
	}
	return p
}

func sizeOf(dirs []string) int64 {
	var n int64
	walkFiles(dirs, func(p string, d fs.DirEntry) {
		if i, err := d.Info(); err == nil {
			n += i.Size()
		}
	})
	return n
}

// cacheDirs are folders inside an app's data folder that only hold things the app can make again.
func cacheDirs(dataDir string) []string {
	names := []string{"Cache", "Code Cache", "GPUCache", "DawnCache", "DawnGraphiteCache", "DawnWebGPUCache", "GrShaderCache", "ShaderCache", "Crashpad",
		filepath.Join("Service Worker", "CacheStorage"), filepath.Join("Service Worker", "ScriptCache"),
		filepath.Join("WebView2", "EBWebView", "Default", "Cache"), filepath.Join("WebView2", "EBWebView", "Default", "Code Cache"),
		filepath.Join("WebView2", "EBWebView", "GrShaderCache"), filepath.Join("WebView2", "EBWebView", "ShaderCache"),
		filepath.Join("EBWebView", "Default", "Cache"), filepath.Join("window", "Default", "Cache"), filepath.Join("window", "Default", "Code Cache")}
	var out []string
	for _, n := range names {
		out = append(out, existing(filepath.Join(dataDir, n))...)
	}
	return out
}

// stuckFiles are files left by an update that did not finish.
func stuckFiles(a Installed) []string {
	var out []string
	dirs := append([]string{}, a.Data...)
	if a.Dir != "" {
		dirs = append(dirs, a.Dir)
	}
	for _, d := range dirs {
		for _, pat := range []string{"*.exe.new", "*.exe.old", "*.part", "*.download", "*.crdownload", "update-*.tmp", "*.lock"} {
			m, _ := filepath.Glob(filepath.Join(d, pat))
			out = append(out, m...)
		}
	}
	return out
}

func backupsOf(data []string) []string {
	var out []string
	for _, d := range data {
		m, _ := filepath.Glob(d + ".backup-*")
		out = append(out, m...)
	}
	return out
}

// RepairStep is one thing done to an app, with what happened.
type RepairStep struct {
	Step string `json:"step"`
	OK   bool   `json:"ok"`
	Note string `json:"note"`
}

func findApp(name string) (Installed, error) {
	for _, a := range myApps() {
		if a.Name == name {
			return a, nil
		}
	}
	return Installed{}, errors.New("not found")
}

// repair runs the gentle steps: close, remove stuck update files, clear cache, check the program file, make the shortcut again.
func repair(name string) []RepairStep {
	a, err := findApp(name)
	if err != nil {
		return []RepairStep{{"find", false, err.Error()}}
	}
	var steps []RepairStep
	add := func(step string, err error, note string) {
		s := RepairStep{Step: step, OK: err == nil, Note: note}
		if err != nil {
			s.Note = err.Error()
		}
		steps = append(steps, s)
	}
	// 1. close it (a frozen window is often the whole problem)
	if a.Exe != "" && a.Running {
		add("close", killExe(a.Exe), "")
		time.Sleep(800 * time.Millisecond)
	}
	// 2. leftovers of an unfinished update
	removed := 0
	for _, f := range stuckFiles(a) {
		if strings.HasSuffix(strings.ToLower(f), ".exe.new") && a.Exe != "" {
			if _, err := os.Stat(a.Exe); err != nil { // the old one is gone: the new file is the app
				if os.Rename(f, a.Exe) == nil {
					removed++
					continue
				}
			}
		}
		if os.Remove(f) == nil {
			removed++
		}
	}
	add("stuck", nil, fmt.Sprint(removed))
	// 3. cache
	var freed int64
	for _, d := range a.Data {
		for _, c := range cacheDirs(d) {
			freed += sizeOf([]string{c})
			os.RemoveAll(c)
		}
	}
	add("cache", nil, fmt.Sprint(freed))
	// 4. the program file itself
	if a.Exe != "" {
		var e error
		for _, p := range checkApp(a) {
			if p == "missing" || p == "damaged" {
				e = errors.New(p)
			}
		}
		add("file", e, "")
	}
	// 5. shortcut in the Start menu / applications menu
	if a.Exe != "" && a.Kind != "app" {
		add("shortcut", makeShortcut(a.Name, a.Exe), "")
	}
	return steps
}

// resetSettings moves the app's data folders aside (name.backup-date), so the app starts fresh.
// Nothing is deleted: restoreSettings puts them back.
func resetSettings(name string) []RepairStep {
	a, err := findApp(name)
	if err != nil {
		return []RepairStep{{"find", false, err.Error()}}
	}
	if a.Exe != "" && a.Running {
		killExe(a.Exe)
		time.Sleep(800 * time.Millisecond)
	}
	var steps []RepairStep
	stamp := time.Now().Format("2006-01-02-150405")
	for _, d := range a.Data {
		err := os.Rename(d, d+".backup-"+stamp)
		steps = append(steps, RepairStep{"reset", err == nil, filepath.Base(d)})
	}
	return steps
}

func restoreSettings(name, backup string) []RepairStep {
	a, err := findApp(name)
	if err != nil {
		return []RepairStep{{"find", false, err.Error()}}
	}
	ok := false
	for _, b := range a.Backups {
		if b == backup {
			ok = true
		}
	}
	if !ok {
		return []RepairStep{{"restore", false, "unknown backup"}}
	}
	if a.Exe != "" && a.Running {
		killExe(a.Exe)
		time.Sleep(800 * time.Millisecond)
	}
	orig := backup[:strings.LastIndex(backup, ".backup-")]
	if _, err := os.Stat(orig); err == nil {
		os.Rename(orig, orig+".backup-"+time.Now().Format("2006-01-02-150405")) // keep the current one too
	}
	err = os.Rename(backup, orig)
	return []RepairStep{{"restore", err == nil, filepath.Base(orig)}}
}

// downloadFor picks the right file for this computer from an App Store entry.
func downloadFor(s *storeApp, kind string) (url, name string) {
	osName := map[string]string{"windows": "windows", "darwin": "mac", "linux": "linux"}[goos]
	for _, d := range s.Downloads {
		if d.OS != osName {
			continue
		}
		l := strings.ToLower(d.Label + " " + d.Name)
		switch {
		case kind == "portable" && (strings.Contains(l, "portable") || d.Label == "App"):
			return d.URL, d.Name
		case kind != "portable" && goos == "windows" && strings.Contains(l, "install"):
			return d.URL, d.Name
		}
	}
	for _, d := range s.Downloads {
		if d.OS == osName {
			if goos == "darwin" && goarch == "arm64" && strings.Contains(strings.ToLower(d.Name), "x64") {
				continue
			}
			if goos == "darwin" && goarch == "amd64" && strings.Contains(strings.ToLower(d.Name), "arm64") {
				continue
			}
			return d.URL, d.Name
		}
	}
	return "", ""
}

// reinstall downloads the newest version and starts its installer (or replaces the portable file).
func reinstall(name string) []RepairStep {
	a, err := findApp(name)
	if err != nil {
		return []RepairStep{{"find", false, err.Error()}}
	}
	s := matchStore(a.Name, a.Exe)
	if s == nil {
		return []RepairStep{{"download", false, "not in the App Store"}}
	}
	url, fname := downloadFor(s, a.Kind)
	if url == "" {
		return []RepairStep{{"download", false, "no file for this computer"}}
	}
	if a.Exe != "" && a.Running {
		killExe(a.Exe)
		time.Sleep(800 * time.Millisecond)
	}
	dir := filepath.Join(os.TempDir(), "FixKit")
	os.MkdirAll(dir, 0o755)
	dst := filepath.Join(dir, filepath.Base(fname))
	if err := download(url, dst); err != nil {
		return []RepairStep{{"download", false, err.Error()}}
	}
	steps := []RepairStep{{"download", true, fname}}
	if a.Kind == "portable" && a.Exe != "" && strings.EqualFold(filepath.Ext(dst), ".exe") && !strings.Contains(strings.ToLower(fname), "setup") {
		os.Rename(a.Exe, a.Exe+".old")
		if err := copyFile(dst, a.Exe); err != nil {
			os.Rename(a.Exe+".old", a.Exe)
			return append(steps, RepairStep{"install", false, err.Error()})
		}
		os.Remove(a.Exe + ".old")
		return append(steps, RepairStep{"install", true, ""})
	}
	err = runInstaller(dst)
	return append(steps, RepairStep{"install", err == nil, errText(err)})
}

func download(url, dst string) error {
	c := &http.Client{Timeout: 10 * time.Minute}
	r, err := c.Get(url)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", r.StatusCode)
	}
	f, err := os.Create(dst + ".part")
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r.Body)
	f.Close()
	if err != nil {
		os.Remove(dst + ".part")
		return err
	}
	os.Remove(dst)
	return os.Rename(dst+".part", dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// dataDir is where FixKit keeps its own small files.
func dataDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = os.TempDir()
	}
	d = filepath.Join(d, "Servisas")
	os.MkdirAll(d, 0o755)
	return d
}
