//go:build !windows

package main

// FixKit on a Mac or Linux computer.

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var isMac = runtime.GOOS == "darwin"

func home() string { h, _ := os.UserHomeDir(); return h }

func run(name string, args ...string) string {
	b, _ := exec.Command(name, args...).Output()
	return strings.TrimSpace(string(b))
}

// ---------- junk ----------

func junkTargets() []Junk {
	h := home()
	day := 24 * time.Hour
	if isMac {
		lib := filepath.Join(h, "Library")
		return []Junk{
			{ID: "usercache", Paths: existing(filepath.Join(lib, "Caches")), Safe: true},
			{ID: "trash", Special: "trash"},
			{ID: "logs", Paths: existing(filepath.Join(lib, "Logs")), Safe: true, MinAge: 7 * day},
			{ID: "crash", Paths: existing(filepath.Join(lib, "Logs", "DiagnosticReports")), Safe: true},
			{ID: "chrome", Paths: existing(filepath.Join(lib, "Application Support", "Google", "Chrome", "*", "Code Cache"), filepath.Join(lib, "Application Support", "Google", "Chrome", "*", "GPUCache")), Safe: true},
			{ID: "xcode", Paths: existing(filepath.Join(lib, "Developer", "Xcode", "DerivedData")), Safe: false},
			{ID: "temp", Paths: existing(os.TempDir()), Safe: true, MinAge: day},
		}
	}
	c := filepath.Join(h, ".cache")
	return []Junk{
		{ID: "usercache", Paths: existing(c), Safe: true},
		{ID: "trash", Special: "trash"},
		{ID: "thumbs", Paths: existing(filepath.Join(c, "thumbnails")), Safe: true},
		{ID: "temp", Paths: existing("/tmp", "/var/tmp"), Safe: true, MinAge: day},
		{ID: "crash", Paths: existing("/var/crash"), Safe: false},
		{ID: "chrome", Paths: existing(filepath.Join(h, ".config", "google-chrome", "*", "Code Cache"), filepath.Join(h, ".config", "chromium", "*", "Code Cache")), Safe: true},
	}
}

func trashDirs() []string {
	if isMac {
		return existing(filepath.Join(home(), ".Trash"))
	}
	return existing(filepath.Join(home(), ".local", "share", "Trash", "files"), filepath.Join(home(), ".local", "share", "Trash", "info"))
}

func trashInfo() (int64, int) {
	var n int64
	c := 0
	walkFiles(trashDirs(), func(p string, d os.DirEntry) {
		if i, err := d.Info(); err == nil {
			n += i.Size()
			c++
		}
	})
	return n, c
}

func emptyTrash() error {
	if isMac {
		return exec.Command("osascript", "-e", `tell application "Finder" to empty trash`).Run()
	}
	for _, d := range trashDirs() {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			os.RemoveAll(filepath.Join(d, e.Name()))
		}
	}
	return nil
}

func trashFile(p string) error {
	if isMac {
		return exec.Command("osascript", "-e", `tell application "Finder" to delete POSIX file "`+strings.ReplaceAll(p, `"`, `\"`)+`"`).Run()
	}
	if exec.Command("gio", "trash", p).Run() == nil {
		return nil
	}
	return os.Remove(p)
}

// ---------- startup ----------

type StartupItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Where   string `json:"where"`
	On      bool   `json:"on"`
	Admin   bool   `json:"admin"`
}

func startupDir() string {
	if isMac {
		return filepath.Join(home(), "Library", "LaunchAgents")
	}
	return filepath.Join(home(), ".config", "autostart")
}

func startupItems() []StartupItem {
	var out []StartupItem
	ents, _ := os.ReadDir(startupDir())
	for _, e := range ents {
		n := e.Name()
		on := !strings.HasSuffix(n, ".off")
		base := strings.TrimSuffix(n, ".off")
		if !strings.HasSuffix(base, ".plist") && !strings.HasSuffix(base, ".desktop") {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(startupDir(), n))
		name, cmd := strings.TrimSuffix(strings.TrimSuffix(base, ".plist"), ".desktop"), ""
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "Name=") {
				name = strings.TrimPrefix(l, "Name=")
			}
			if strings.HasPrefix(l, "Exec=") {
				cmd = strings.TrimPrefix(l, "Exec=")
			}
			if strings.HasPrefix(l, "Hidden=true") || strings.HasPrefix(l, "X-GNOME-Autostart-enabled=false") {
				on = false
			}
		}
		out = append(out, StartupItem{ID: "user|" + base, Name: name, Command: cmd, Where: "user", On: on})
	}
	sort.Slice(out, func(a, b int) bool { return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name) })
	return out
}

// setStartup turns an item off by renaming it to name.off (and back), so nothing is lost.
func setStartup(id string, on bool) error {
	_, name, _ := strings.Cut(id, "|")
	if name == "" || strings.ContainsAny(name, "/\\") {
		return errors.New("bad id")
	}
	p := filepath.Join(startupDir(), name)
	if on {
		return os.Rename(p+".off", p)
	}
	if isMac {
		exec.Command("launchctl", "unload", p).Run()
	}
	return os.Rename(p, p+".off")
}

// ---------- programs ----------

type Proc struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
	Mem   uint64 `json:"mem"`
	Path  string `json:"path"`
	Crit  bool   `json:"crit"`
}

func processes() []Proc {
	b, _ := exec.Command("ps", "-axo", "rss=,comm=").Output()
	by := map[string]*Proc{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		kb, _ := strconv.ParseUint(f[0], 10, 64)
		path := strings.Join(f[1:], " ")
		name := filepath.Base(path)
		p := by[name]
		if p == nil {
			p = &Proc{Name: name, Path: path, Crit: map[string]bool{"launchd": true, "kernel_task": true, "WindowServer": true, "systemd": true, "Xorg": true, "loginwindow": true, "servisas": true, "Servisas": true, "fixkit": true, "FixKit": true}[name]}
			by[name] = p
		}
		p.Count++
		p.Mem += kb * 1024
	}
	out := make([]Proc, 0, len(by))
	for _, p := range by {
		out = append(out, *p)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Mem > out[b].Mem })
	if len(out) > 60 {
		out = out[:60]
	}
	return out
}

func endProcess(name string) error {
	for _, p := range processes() {
		if p.Name == name && p.Crit {
			return errors.New("system")
		}
	}
	return exec.Command("pkill", "-x", name).Run()
}

func runningExes() map[string]bool {
	out := map[string]bool{}
	for _, p := range processes() {
		out[strings.ToLower(p.Name)] = true
	}
	return out
}

func killExe(exe string) error { return endProcess(filepath.Base(exe)) }

// ---------- computer ----------

type Drive struct {
	Root  string `json:"root"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
}

func statDrive(root, label, kind string) (Drive, bool) {
	var s syscall.Statfs_t
	if syscall.Statfs(root, &s) != nil || s.Blocks == 0 {
		return Drive{}, false
	}
	return Drive{root, label, kind, uint64(s.Blocks) * uint64(s.Bsize), uint64(s.Bavail) * uint64(s.Bsize)}, true
}

func drives() []Drive {
	var out []Drive
	if d, ok := statDrive("/", "System", "fixed"); ok {
		out = append(out, d)
	}
	for _, base := range []string{"/Volumes", "/media/" + os.Getenv("USER"), "/run/media/" + os.Getenv("USER"), "/mnt"} {
		ents, _ := os.ReadDir(base)
		for _, e := range ents {
			p := filepath.Join(base, e.Name())
			if r, _ := filepath.EvalSymlinks(p); r == "/" {
				continue
			}
			if d, ok := statDrive(p, e.Name(), "usb"); ok {
				out = append(out, d)
			}
		}
	}
	return out
}

func sysInfo() map[string]any {
	name, _ := os.Hostname()
	info := map[string]any{"name": name, "cores": runtime.NumCPU()}
	if isMac {
		info["os"] = "macOS " + run("sw_vers", "-productVersion")
		info["cpu"] = run("sysctl", "-n", "machdep.cpu.brand_string")
		t, _ := strconv.ParseUint(run("sysctl", "-n", "hw.memsize"), 10, 64)
		info["memTotal"] = t
		if m := regexp.MustCompile(`sec = (\d+)`).FindStringSubmatch(run("sysctl", "-n", "kern.boottime")); m != nil {
			s, _ := strconv.ParseInt(m[1], 10, 64)
			info["uptime"] = time.Now().Unix() - s
		}
		vm := run("vm_stat")
		page := 4096.0
		if m := regexp.MustCompile(`page size of (\d+)`).FindStringSubmatch(vm); m != nil {
			page, _ = strconv.ParseFloat(m[1], 64)
		}
		var free float64
		for _, k := range []string{"Pages free", "Pages inactive", "Pages speculative"} {
			if m := regexp.MustCompile(k + `:\s+(\d+)`).FindStringSubmatch(vm); m != nil {
				v, _ := strconv.ParseFloat(m[1], 64)
				free += v * page
			}
		}
		if t > 0 {
			info["memUsed"] = t - uint64(free)
		}
		return info
	}
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		if m := regexp.MustCompile(`PRETTY_NAME="?([^"\n]+)`).FindSubmatch(b); m != nil {
			info["os"] = string(m[1])
		}
	}
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		if m := regexp.MustCompile(`model name\s*:\s*(.+)`).FindSubmatch(b); m != nil {
			info["cpu"] = strings.TrimSpace(string(m[1]))
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		get := func(k string) uint64 {
			if m := regexp.MustCompile(k + `:\s+(\d+)`).FindSubmatch(b); m != nil {
				v, _ := strconv.ParseUint(string(m[1]), 10, 64)
				return v * 1024
			}
			return 0
		}
		info["memTotal"], info["memUsed"] = get("MemTotal"), get("MemTotal")-get("MemAvailable")
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		f, _ := strconv.ParseFloat(strings.Fields(string(b))[0], 64)
		info["uptime"] = int64(f)
	}
	if b, err := os.ReadFile("/sys/class/power_supply/BAT0/capacity"); err == nil {
		pct, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		st, _ := os.ReadFile("/sys/class/power_supply/BAT0/status")
		info["battery"] = map[string]any{"percent": pct, "plugged": !strings.HasPrefix(string(st), "Discharging")}
	}
	return info
}

// ---------- tools ----------

type Tool struct {
	ID    string `json:"id"`
	Admin bool   `json:"admin"`
	Kind  string `json:"kind"`
}

func tools() []Tool {
	if isMac {
		return []Tool{{"flushdns", true, "fix"}, {"finder", false, "fix"}, {"diskhealth", false, "check"}, {"battery", false, "check"}, {"winupdate", false, "open"}, {"storage", false, "open"}}
	}
	return []Tool{{"flushdns", true, "fix"}, {"diskhealth", false, "check"}, {"battery", false, "check"}}
}

func runTool(id string) (string, error) {
	switch id {
	case "flushdns":
		if isMac {
			return "", exec.Command("osascript", "-e", `do shell script "dscacheutil -flushcache; killall -HUP mDNSResponder" with administrator privileges`).Run()
		}
		b, err := exec.Command("resolvectl", "flush-caches").CombinedOutput()
		return string(b), err
	case "finder":
		return "", exec.Command("killall", "Finder").Run()
	case "diskhealth":
		if isMac {
			return run("diskutil", "info", "/") + "\n" + run("diskutil", "list"), nil
		}
		return run("lsblk", "-o", "NAME,MODEL,SIZE,TYPE,MOUNTPOINT,ROTA"), nil
	case "battery":
		if isMac {
			return run("system_profiler", "SPPowerDataType"), nil
		}
		return run("sh", "-c", "upower -i $(upower -e | grep BAT) 2>/dev/null || cat /sys/class/power_supply/BAT0/uevent"), nil
	case "winupdate":
		return "", exec.Command("open", "x-apple.systempreferences:com.apple.Software-Update-Settings.extension").Run()
	case "storage":
		return "", exec.Command("open", "x-apple.systempreferences:com.apple.settings.Storage").Run()
	}
	return "", errors.New("unknown")
}

type Plan struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

func powerPlans() []Plan {
	if isMac {
		return nil
	}
	cur := run("powerprofilesctl", "get")
	if cur == "" {
		return nil
	}
	var out []Plan
	for _, p := range []string{"power-saver", "balanced", "performance"} {
		out = append(out, Plan{p, p, p == cur})
	}
	return out
}

func setPowerPlan(id string) {
	if id == "power-saver" || id == "balanced" || id == "performance" {
		exec.Command("powerprofilesctl", "set", id).Run()
	}
}

// ---------- my apps ----------

func installedApps() []Installed {
	var out []Installed
	seen := map[string]bool{}
	for _, s := range storeApps() {
		key := strings.ToLower(s.Name)
		if seen[key] {
			continue
		}
		if isMac {
			for _, base := range []string{"/Applications", filepath.Join(home(), "Applications")} {
				p := filepath.Join(base, s.Name+".app")
				if _, err := os.Stat(p); err == nil && !seen[key] {
					seen[key] = true
					ver := run("defaults", "read", filepath.Join(p, "Contents", "Info"), "CFBundleShortVersionString")
					exe := run("defaults", "read", filepath.Join(p, "Contents", "Info"), "CFBundleExecutable")
					out = append(out, Installed{Name: s.Name, Version: ver, Dir: p, Exe: filepath.Join(p, "Contents", "MacOS", exe), Kind: "app"})
				}
			}
			continue
		}
		for _, d := range s.Downloads {
			if d.OS != "linux" || !strings.HasSuffix(d.Name, ".AppImage") {
				continue
			}
			prefix := strings.SplitN(d.Name, "-", 2)[0]
			for _, base := range []string{filepath.Join(home(), "Applications"), filepath.Join(home(), "Downloads"), filepath.Join(home(), ".local", "bin"), filepath.Join(home(), "Desktop")} {
				m, _ := filepath.Glob(filepath.Join(base, prefix+"*.AppImage"))
				if len(m) > 0 && !seen[key] {
					seen[key] = true
					ver := ""
					if v := regexp.MustCompile(`-(\d+\.\d+\.\d+)`).FindStringSubmatch(filepath.Base(m[0])); v != nil {
						ver = v[1]
					}
					out = append(out, Installed{Name: s.Name, Version: ver, Dir: filepath.Dir(m[0]), Exe: m[0], Kind: "appimage"})
				}
			}
		}
		// installed from the .deb
		if !seen[key] {
			for _, n := range []string{strings.ToLower(strings.ReplaceAll(s.Name, " ", "-")), strings.ToLower(strings.ReplaceAll(s.Name, " ", ""))} {
				if p, err := exec.LookPath(n); err == nil {
					seen[key] = true
					ver := run("dpkg-query", "-W", "-f=${Version}", n)
					out = append(out, Installed{Name: s.Name, Version: ver, Dir: filepath.Dir(p), Exe: p, Kind: "installed"})
					break
				}
			}
		}
	}
	return out
}

func appDataDirs(name, exe string) []string {
	var c []string
	cfg, _ := os.UserConfigDir()
	cache, _ := os.UserCacheDir()
	for _, n := range []string{name, strings.ReplaceAll(name, " ", ""), strings.ToLower(strings.ReplaceAll(name, " ", "-")), strings.ToLower(name)} {
		c = append(c, filepath.Join(cfg, n), filepath.Join(cache, n))
	}
	return existing(c...)
}

func makeShortcut(name, exe string) error {
	if isMac {
		return nil
	}
	dir := filepath.Join(home(), ".local", "share", "applications")
	os.MkdirAll(dir, 0o755)
	body := "[Desktop Entry]\nType=Application\nName=" + name + "\nExec=\"" + exe + "\"\nTerminal=false\nCategories=Utility;\n"
	return os.WriteFile(filepath.Join(dir, strings.ToLower(strings.ReplaceAll(name, " ", "-"))+".desktop"), []byte(body), 0o644)
}

func launch(exe string) error {
	if exe == "" {
		return errors.New("no program")
	}
	if isMac {
		if i := strings.Index(exe, ".app/"); i > 0 {
			return exec.Command("open", exe[:i+4]).Start()
		}
	}
	c := exec.Command(exe)
	c.Dir = filepath.Dir(exe)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

func runInstaller(p string) error {
	if isMac {
		return exec.Command("open", p).Start()
	}
	if strings.HasSuffix(p, ".AppImage") {
		os.Chmod(p, 0o755)
	}
	return exec.Command("xdg-open", p).Start()
}

func revealPath(p string) {
	if isMac {
		exec.Command("open", "-R", p).Start()
		return
	}
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		p = filepath.Dir(p)
	}
	exec.Command("xdg-open", p).Start()
}
