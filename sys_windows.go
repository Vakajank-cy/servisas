package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	psapi              = windows.NewLazySystemDLL("psapi.dll")
	pGetProcMemInfo    = psapi.NewProc("GetProcessMemoryInfo")
	pGlobalMemStatus   = kernel32.NewProc("GlobalMemoryStatusEx")
	pGetTickCount64    = kernel32.NewProc("GetTickCount64")
	pGetPowerStatus    = kernel32.NewProc("GetSystemPowerStatus")
	pSHQueryRecycleBin = shell32.NewProc("SHQueryRecycleBinW")
	pSHEmptyRecycleBin = shell32.NewProc("SHEmptyRecycleBinW")
	pSHFileOperation   = shell32.NewProc("SHFileOperationW")
)

func env(k string) string { return os.Getenv(k) }

func hidden(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return c
}

// ---------- junk ----------

func junkTargets() []Junk {
	la, ad, win, pd := env("LOCALAPPDATA"), env("APPDATA"), env("WINDIR"), env("PROGRAMDATA")
	browser := func(base string) []string {
		return existing(filepath.Join(base, "*", "Cache", "Cache_Data"), filepath.Join(base, "*", "Code Cache"), filepath.Join(base, "*", "GPUCache"),
			filepath.Join(base, "*", "Service Worker", "CacheStorage"), filepath.Join(base, "ShaderCache"), filepath.Join(base, "GrShaderCache"))
	}
	day := 24 * time.Hour
	return []Junk{
		{ID: "temp", Paths: existing(env("TEMP"), filepath.Join(la, "Temp")), Safe: true, MinAge: day},
		{ID: "wintemp", Paths: existing(filepath.Join(win, "Temp")), Safe: true, MinAge: day},
		{ID: "trash", Special: "trash", Safe: false},
		{ID: "chrome", Paths: browser(filepath.Join(la, "Google", "Chrome", "User Data")), Safe: true},
		{ID: "edge", Paths: browser(filepath.Join(la, "Microsoft", "Edge", "User Data")), Safe: true},
		{ID: "brave", Paths: browser(filepath.Join(la, "BraveSoftware", "Brave-Browser", "User Data")), Safe: true},
		{ID: "firefox", Paths: existing(filepath.Join(la, "Mozilla", "Firefox", "Profiles", "*", "cache2")), Safe: true},
		{ID: "opera", Paths: existing(filepath.Join(la, "Opera Software", "*", "Cache"), filepath.Join(ad, "Opera Software", "*", "Cache")), Safe: true},
		{ID: "discord", Paths: existing(filepath.Join(ad, "discord", "Cache"), filepath.Join(ad, "discord", "Code Cache"), filepath.Join(ad, "discord", "GPUCache")), Safe: true},
		{ID: "teams", Paths: existing(filepath.Join(ad, "Microsoft", "Teams", "Cache"), filepath.Join(ad, "Microsoft", "Teams", "Service Worker", "CacheStorage")), Safe: true},
		{ID: "inetcache", Paths: existing(filepath.Join(la, "Microsoft", "Windows", "INetCache")), Safe: true},
		{ID: "shaders", Paths: existing(filepath.Join(la, "D3DSCache"), filepath.Join(la, "NVIDIA", "DXCache"), filepath.Join(la, "NVIDIA", "GLCache"), filepath.Join(la, "AMD", "DxCache"), filepath.Join(la, "AMD", "GLCache")), Safe: true},
		{ID: "crash", Paths: existing(filepath.Join(la, "CrashDumps"), filepath.Join(la, "Microsoft", "Windows", "WER", "ReportArchive"), filepath.Join(la, "Microsoft", "Windows", "WER", "ReportQueue"), filepath.Join(pd, "Microsoft", "Windows", "WER", "ReportArchive"), filepath.Join(pd, "Microsoft", "Windows", "WER", "ReportQueue")), Safe: true},
		{ID: "update", Paths: existing(filepath.Join(win, "SoftwareDistribution", "Download")), Safe: false, MinAge: 3 * day},
		{ID: "logs", Paths: existing(filepath.Join(win, "Logs", "CBS"), filepath.Join(win, "Panther")), Safe: false, MinAge: 7 * day},
	}
}

type shQueryRBInfo struct {
	Size     uint32
	_        uint32
	BinSize  int64
	NumItems int64
}

func trashInfo() (int64, int) {
	i := shQueryRBInfo{Size: uint32(unsafe.Sizeof(shQueryRBInfo{}))}
	pSHQueryRecycleBin.Call(0, uintptr(unsafe.Pointer(&i)))
	return i.BinSize, int(i.NumItems)
}

func emptyTrash() error {
	r, _, _ := pSHEmptyRecycleBin.Call(0, 0, 0x1|0x2|0x4) // no confirmation, no progress, no sound
	if r != 0 && r != 0x8000FFFF {                        // E_UNEXPECTED = already empty
		return fmt.Errorf("0x%x", r)
	}
	return nil
}

type shFileOp struct {
	Hwnd          uintptr
	Func          uint32
	From, To      *uint16
	Flags         uint16
	AnyAborted    int32
	NameMappings  uintptr
	ProgressTitle *uint16
}

// trashFile moves one file to the recycle bin.
func trashFile(p string) error {
	from, _ := windows.UTF16FromString(p)
	from = append(from, 0)                                                    // double zero at the end
	op := shFileOp{Func: 3, From: &from[0], Flags: 0x40 | 0x10 | 0x4 | 0x400} // FO_DELETE, ALLOWUNDO, NOCONFIRMATION, SILENT, NOERRORUI
	if r, _, _ := pSHFileOperation.Call(uintptr(unsafe.Pointer(&op))); r != 0 {
		return fmt.Errorf("0x%x", r)
	}
	return nil
}

// ---------- startup apps (the same switches as Task Manager uses) ----------

type StartupItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Where   string `json:"where"` // user, all, folder
	On      bool   `json:"on"`
	Admin   bool   `json:"admin"`
}

const (
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedRun = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
	approvedDir = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\StartupFolder`
)

func approved(root registry.Key, key, name string) bool {
	k, err := registry.OpenKey(root, key, registry.QUERY_VALUE)
	if err != nil {
		return true
	}
	defer k.Close()
	b, _, err := k.GetBinaryValue(name)
	if err != nil || len(b) == 0 {
		return true
	}
	return b[0]%2 == 0 // 02/06 = on, 03/07 = off
}

func startupItems() []StartupItem {
	var out []StartupItem
	for _, r := range []struct {
		root  registry.Key
		where string
	}{{registry.CURRENT_USER, "user"}, {registry.LOCAL_MACHINE, "all"}} {
		k, err := registry.OpenKey(r.root, runKey, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, _ := k.ReadValueNames(-1)
		for _, n := range names {
			cmd, _, _ := k.GetStringValue(n)
			out = append(out, StartupItem{ID: r.where + "|" + n, Name: n, Command: cmd, Where: r.where, On: approved(r.root, approvedRun, n), Admin: r.where == "all"})
		}
		k.Close()
	}
	dir := filepath.Join(env("APPDATA"), `Microsoft\Windows\Start Menu\Programs\Startup`)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if e.IsDir() || strings.EqualFold(e.Name(), "desktop.ini") {
			continue
		}
		out = append(out, StartupItem{ID: "folder|" + e.Name(), Name: strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())), Command: filepath.Join(dir, e.Name()), Where: "folder", On: approved(registry.CURRENT_USER, approvedDir, e.Name())})
	}
	sort.Slice(out, func(a, b int) bool { return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name) })
	return out
}

func setStartup(id string, on bool) error {
	where, name, ok := strings.Cut(id, "|")
	if !ok {
		return errors.New("bad id")
	}
	root, key := registry.CURRENT_USER, approvedRun
	switch where {
	case "all":
		root = registry.LOCAL_MACHINE
	case "folder":
		key = approvedDir
	}
	k, _, err := registry.CreateKey(root, key, registry.SET_VALUE)
	if err != nil {
		return errors.New("admin")
	}
	defer k.Close()
	v := make([]byte, 12)
	if on {
		v[0] = 2
	} else {
		v[0] = 3
		binary.LittleEndian.PutUint64(v[4:], uint64(time.Now().UnixNano()/100+116444736000000000)) // when it was turned off (FILETIME)
	}
	return k.SetBinaryValue(name, v)
}

// ---------- running programs ----------

type Proc struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
	Mem   uint64 `json:"mem"`
	Path  string `json:"path"`
	Crit  bool   `json:"crit"`
}

var critical = map[string]bool{"system": true, "system idle process": true, "registry": true, "smss.exe": true, "csrss.exe": true, "wininit.exe": true, "winlogon.exe": true,
	"services.exe": true, "lsass.exe": true, "svchost.exe": true, "dwm.exe": true, "fontdrvhost.exe": true, "memory compression": true, "secure system": true,
	"lsaiso.exe": true, "sihost.exe": true, "ctfmon.exe": true, "conhost.exe": true, "servisas.exe": true, "fixkit.exe": true, "msmpeng.exe": true, "spoolsv.exe": true}

type pmc struct {
	CB                                                 uint32
	PageFaultCount                                     uint32
	PeakWorkingSetSize, WorkingSetSize                 uintptr
	QuotaPeakPagedPoolUsage, QuotaPagedPoolUsage       uintptr
	QuotaPeakNonPagedPoolUsage, QuotaNonPagedPoolUsage uintptr
	PagefileUsage, PeakPagefileUsage                   uintptr
}

func processes() []Proc {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	by := map[string]*Proc{}
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		name := windows.UTF16ToString(e.ExeFile[:])
		key := strings.ToLower(name)
		p := by[key]
		if p == nil {
			p = &Proc{Name: name, Crit: critical[key] || e.ProcessID <= 4}
			by[key] = p
		}
		p.Count++
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		m := pmc{CB: uint32(unsafe.Sizeof(pmc{}))}
		if r, _, _ := pGetProcMemInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.CB)); r != 0 {
			p.Mem += uint64(m.WorkingSetSize)
		}
		if p.Path == "" {
			buf := make([]uint16, 1024)
			n := uint32(len(buf))
			if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
				p.Path = windows.UTF16ToString(buf[:n])
			}
		}
		windows.CloseHandle(h)
	}
	out := make([]Proc, 0, len(by))
	for _, p := range by {
		if p.Mem > 0 {
			out = append(out, *p)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Mem > out[b].Mem })
	if len(out) > 60 {
		out = out[:60]
	}
	return out
}

func endProcess(name string) error {
	if critical[strings.ToLower(name)] {
		return errors.New("system")
	}
	return hidden("taskkill.exe", "/IM", name, "/T", "/F").Run()
}

func runningExes() map[string]bool {
	out := map[string]bool{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		out[strings.ToLower(windows.UTF16ToString(e.ExeFile[:]))] = true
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

func drives() []Drive {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var out []Drive
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := fmt.Sprintf("%c:\\", 'A'+i)
		rp, _ := windows.UTF16PtrFromString(root)
		kind := map[uint32]string{windows.DRIVE_FIXED: "fixed", windows.DRIVE_REMOVABLE: "usb", windows.DRIVE_REMOTE: "network"}[windows.GetDriveType(rp)]
		if kind == "" {
			continue
		}
		var free, total, all uint64
		if windows.GetDiskFreeSpaceEx(rp, &free, &total, &all) != nil {
			continue
		}
		label := make([]uint16, 261)
		windows.GetVolumeInformation(rp, &label[0], uint32(len(label)), nil, nil, nil, nil, 0)
		out = append(out, Drive{Root: root, Label: windows.UTF16ToString(label), Kind: kind, Total: total, Free: free})
	}
	return out
}

type memStatus struct {
	Length, MemoryLoad                               uint32
	TotalPhys, AvailPhys, TotalPage, AvailPage       uint64
	TotalVirtual, AvailVirtual, AvailExtendedVirtual uint64
}

type powerStatus struct {
	ACLine, BatteryFlag, BatteryLife, SystemStatus uint8
	LifeTime, FullLifeTime                         uint32
}

func sysInfo() map[string]any {
	m := memStatus{}
	m.Length = uint32(unsafe.Sizeof(m))
	pGlobalMemStatus.Call(uintptr(unsafe.Pointer(&m)))
	up, _, _ := pGetTickCount64.Call()
	name, _ := os.Hostname()
	ver, cpu := "", ""
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE); err == nil {
		p, _, _ := k.GetStringValue("ProductName")
		d, _, _ := k.GetStringValue("DisplayVersion")
		b, _, _ := k.GetStringValue("CurrentBuildNumber")
		if b >= "22000" {
			p = strings.Replace(p, "Windows 10", "Windows 11", 1)
		}
		ver = strings.TrimSpace(p + " " + d + " (" + b + ")")
		k.Close()
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE); err == nil {
		cpu, _, _ = k.GetStringValue("ProcessorNameString")
		k.Close()
	}
	info := map[string]any{"name": name, "os": ver, "cpu": strings.TrimSpace(cpu), "cores": runtimeCores(), "memTotal": m.TotalPhys, "memUsed": m.TotalPhys - m.AvailPhys, "uptime": int64(up) / 1000}
	var ps powerStatus
	if r, _, _ := pGetPowerStatus.Call(uintptr(unsafe.Pointer(&ps))); r != 0 && ps.BatteryFlag != 128 && ps.BatteryLife != 255 {
		info["battery"] = map[string]any{"percent": ps.BatteryLife, "plugged": ps.ACLine == 1}
	}
	return info
}

// ---------- repair tools ----------

type Tool struct {
	ID    string `json:"id"`
	Admin bool   `json:"admin"`
	Kind  string `json:"kind"` // fix, check, open
}

func tools() []Tool {
	return []Tool{
		{"flushdns", false, "fix"}, {"explorer", false, "fix"}, {"netreset", true, "fix"}, {"sfc", true, "fix"}, {"dism", true, "fix"},
		{"chkdsk", true, "check"}, {"diskhealth", false, "check"}, {"battery", false, "check"}, {"restore", true, "fix"},
		{"winupdate", false, "open"}, {"storage", false, "open"}, {"troubleshoot", false, "open"},
	}
}

// runAdmin opens a console window as administrator (Windows asks first) that runs the command and stays open.
func runAdmin(cmd string) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	exe, _ := windows.UTF16PtrFromString("cmd.exe")
	args, _ := windows.UTF16PtrFromString("/k " + cmd)
	return windows.ShellExecute(0, verb, exe, args, nil, 1)
}

func openURI(u string) error { return hidden("rundll32.exe", "url.dll,FileProtocolHandler", u).Start() }

func runTool(id string) (string, error) {
	switch id {
	case "flushdns":
		b, err := hidden("ipconfig.exe", "/flushdns").CombinedOutput()
		return oem(b), err
	case "explorer":
		hidden("taskkill.exe", "/IM", "explorer.exe", "/F").Run()
		time.Sleep(700 * time.Millisecond)
		return "", exec.Command(filepath.Join(env("WINDIR"), "explorer.exe")).Start()
	case "netreset":
		return "started", runAdmin("netsh winsock reset & netsh int ip reset & ipconfig /flushdns & echo. & echo Restart the computer to finish. / Perkrauk kompiuteri.")
	case "sfc":
		return "started", runAdmin("sfc /scannow")
	case "dism":
		return "started", runAdmin("DISM /Online /Cleanup-Image /RestoreHealth")
	case "chkdsk":
		return "started", runAdmin("chkdsk " + strings.TrimSuffix(env("SystemDrive"), `\`) + " /scan")
	case "restore":
		return "started", runAdmin(`powershell -NoProfile -Command "Enable-ComputerRestore -Drive '$env:SystemDrive\'; Checkpoint-Computer -Description 'FixKit' -RestorePointType MODIFY_SETTINGS; Write-Host OK"`)
	case "diskhealth":
		b, err := hidden("powershell.exe", "-NoProfile", "-Command", "Get-PhysicalDisk | Select-Object FriendlyName,MediaType,HealthStatus,OperationalStatus,@{n='SizeGB';e={[math]::Round($_.Size/1GB)}} | Format-Table -AutoSize | Out-String -Width 200").CombinedOutput()
		return oem(b), err
	case "battery":
		p := filepath.Join(os.TempDir(), "battery-report.html")
		if b, err := hidden("powercfg.exe", "/batteryreport", "/output", p).CombinedOutput(); err != nil {
			return oem(b), err
		}
		return "", openURI(p)
	case "winupdate":
		return "", openURI("ms-settings:windowsupdate")
	case "storage":
		return "", openURI("ms-settings:storagesense")
	case "troubleshoot":
		return "", openURI("ms-settings:troubleshoot")
	}
	return "", errors.New("unknown")
}

// oem turns console output into readable text (it is usually plain ASCII; Lithuanian letters may be lost).
func oem(b []byte) string { return strings.TrimSpace(strings.ReplaceAll(string(b), "\r", "")) }

// ---------- power plans ----------

type Plan struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

var planRx = regexp.MustCompile(`([0-9a-fA-F]{8}-[0-9a-fA-F-]{27})\s+\((.+?)\)\s*(\*)?`)

func powerPlans() []Plan {
	b, _ := hidden("powercfg.exe", "/list").Output()
	var out []Plan
	for _, m := range planRx.FindAllStringSubmatch(string(b), -1) {
		out = append(out, Plan{m[1], m[2], m[3] == "*"})
	}
	return out
}

func setPowerPlan(id string) {
	if regexp.MustCompile(`^[0-9a-fA-F-]{36}$`).MatchString(id) {
		hidden("powercfg.exe", "/setactive", id).Run()
	}
}

// ---------- my apps on Windows ----------

func installedApps() []Installed {
	var out []Installed
	seen := map[string]bool{}
	for _, r := range []struct {
		root   registry.Key
		access uint32
	}{{registry.CURRENT_USER, 0}, {registry.LOCAL_MACHINE, registry.WOW64_64KEY}, {registry.LOCAL_MACHINE, registry.WOW64_32KEY}} {
		k, err := registry.OpenKey(r.root, `Software\Microsoft\Windows\CurrentVersion\Uninstall`, registry.ENUMERATE_SUB_KEYS|r.access)
		if err != nil {
			continue
		}
		subs, _ := k.ReadSubKeyNames(-1)
		for _, s := range subs {
			sk, err := registry.OpenKey(k, s, registry.QUERY_VALUE|r.access)
			if err != nil {
				continue
			}
			pub, _, _ := sk.GetStringValue("Publisher")
			name, _, _ := sk.GetStringValue("DisplayName")
			if !strings.Contains(strings.ToLower(pub), "vakaris") && !strings.Contains(strings.ToLower(pub), "vakajank") {
				sk.Close()
				continue
			}
			a := Installed{Name: name, Kind: "installed"}
			a.Version, _, _ = sk.GetStringValue("DisplayVersion")
			a.Dir, _, _ = sk.GetStringValue("InstallLocation")
			a.Uninstall, _, _ = sk.GetStringValue("UninstallString")
			icon, _, _ := sk.GetStringValue("DisplayIcon")
			sk.Close()
			if icon = strings.Trim(strings.Split(icon, ",")[0], `"`); strings.HasSuffix(strings.ToLower(icon), ".exe") && !strings.Contains(strings.ToLower(filepath.Base(icon)), "uninstall") {
				a.Exe = icon
			} else if a.Dir != "" {
				a.Exe = findExe(a.Dir, name)
			}
			if !seen[strings.ToLower(name)] {
				seen[strings.ToLower(name)] = true
				out = append(out, a)
			}
		}
		k.Close()
	}
	// portable programs (one .exe) from the App Store, in the usual places
	home, _ := os.UserHomeDir()
	places := []string{filepath.Join(home, "Desktop"), filepath.Join(home, "Downloads"), filepath.Join(home, "Documents"), filepath.Join(env("LOCALAPPDATA"), "Programs"), filepath.Join(home, "OneDrive", "Desktop")}
	for _, s := range storeApps() {
		for _, d := range s.Downloads {
			if d.OS != "windows" || !strings.HasSuffix(strings.ToLower(d.Name), ".exe") || strings.Contains(strings.ToLower(d.Name), "setup") || seen[strings.ToLower(s.Name)] {
				continue
			}
			for _, pl := range places {
				for _, pat := range []string{filepath.Join(pl, d.Name), filepath.Join(pl, "*", d.Name)} {
					m, _ := filepath.Glob(pat)
					if len(m) > 0 && !seen[strings.ToLower(s.Name)] {
						seen[strings.ToLower(s.Name)] = true
						out = append(out, Installed{Name: s.Name, Exe: m[0], Dir: filepath.Dir(m[0]), Kind: "portable"})
					}
				}
			}
		}
	}
	sort.Slice(out, func(a, b int) bool { return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name) })
	return out
}

func findExe(dir, name string) string {
	for _, n := range []string{name + ".exe", strings.ReplaceAll(name, " ", "") + ".exe", strings.ReplaceAll(name, " ", "-") + ".exe"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return filepath.Join(dir, n)
		}
	}
	m, _ := filepath.Glob(filepath.Join(dir, "*.exe"))
	for _, p := range m {
		if b := strings.ToLower(filepath.Base(p)); !strings.Contains(b, "uninstall") && !strings.Contains(b, "update") && !strings.Contains(b, "crashpad") {
			return p
		}
	}
	return ""
}

func appDataDirs(name, exe string) []string {
	base := strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe))
	var c []string
	for _, n := range []string{name, strings.ReplaceAll(name, " ", ""), strings.ToLower(strings.ReplaceAll(name, " ", "-")), base} {
		if n == "" {
			continue
		}
		c = append(c, filepath.Join(env("APPDATA"), n), filepath.Join(env("LOCALAPPDATA"), n))
	}
	return existing(c...)
}

func makeShortcut(name, exe string) error {
	lnk := filepath.Join(env("APPDATA"), `Microsoft\Windows\Start Menu\Programs`, name+".lnk")
	q := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	ps := fmt.Sprintf("$s=(New-Object -ComObject WScript.Shell).CreateShortcut('%s');$s.TargetPath='%s';$s.WorkingDirectory='%s';$s.Save()", q(lnk), q(exe), q(filepath.Dir(exe)))
	return hidden("powershell.exe", "-NoProfile", "-Command", ps).Run()
}

func launch(exe string) error {
	if exe == "" {
		return errors.New("no program")
	}
	c := exec.Command(exe)
	c.Dir = filepath.Dir(exe)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

func runInstaller(p string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	f, _ := windows.UTF16PtrFromString(p)
	return windows.ShellExecute(0, verb, f, nil, nil, 1)
}

func revealPath(p string) {
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		exec.Command("explorer.exe", "/select,", p).Start()
		return
	}
	exec.Command("explorer.exe", p).Start()
}
