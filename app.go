package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed ui
var uiFiles embed.FS

var (
	goos      = runtime.GOOS
	goarch    = runtime.GOARCH
	isWindows = runtime.GOOS == "windows"
)

type Settings struct {
	Lang string `json:"lang"`
}

type App struct {
	mu    sync.Mutex
	token string
	set   Settings
	extra func(w http.ResponseWriter, r *http.Request) bool
	junk  []Junk
	busy  map[string]bool
}

func (a *App) load() {
	b, _ := os.ReadFile(filepath.Join(dataDir(), "settings.json"))
	json.Unmarshal(b, &a.set)
	a.busy = map[string]bool{}
}

func (a *App) save() {
	b, _ := json.MarshalIndent(a.set, "", " ")
	os.WriteFile(filepath.Join(dataDir(), "settings.json"), b, 0o644)
}

// netTest checks the internet: name lookup and a small download.
func netTest() map[string]any {
	res := map[string]any{}
	t0 := time.Now()
	_, err := net.LookupHost("github.com")
	res["dns"] = err == nil
	res["dnsMs"] = time.Since(t0).Milliseconds()
	c := &http.Client{Timeout: 15 * time.Second}
	t1 := time.Now()
	r, err := c.Get("https://github.com/")
	res["web"] = err == nil
	if err == nil {
		n, _ := io.Copy(io.Discard, io.LimitReader(r.Body, 4<<20))
		r.Body.Close()
		res["webMs"] = time.Since(t1).Milliseconds()
		if s := time.Since(t1).Seconds(); s > 0 {
			res["kbps"] = int(float64(n) / 1024 / s)
		}
	}
	return res
}

func (a *App) handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fsSub(uiFiles, "ui")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	out := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	api := func(path string, f func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Servisas") != a.token {
				http.Error(w, "forbidden", 403)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			f(w, r)
		})
	}
	read := func(r *http.Request, v any) { json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(v) }

	api("/api/state", func(w http.ResponseWriter, r *http.Request) {
		updateMu.Lock()
		u := upd
		updateMu.Unlock()
		out(w, map[string]any{"version": appVersion, "os": goos, "lang": a.set.Lang, "update": u, "info": sysInfo(), "drives": drives()})
	})
	api("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		var s Settings
		read(r, &s)
		a.mu.Lock()
		if s.Lang != "" {
			a.set.Lang = s.Lang
			setLang(s.Lang)
		}
		a.save()
		a.mu.Unlock()
		out(w, map[string]bool{"ok": true})
	})
	api("/api/junk/scan", func(w http.ResponseWriter, r *http.Request) {
		j := scanJunk()
		a.mu.Lock()
		a.junk = j
		a.mu.Unlock()
		out(w, j)
	})
	api("/api/junk/clean", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ IDs []string }
		read(r, &req)
		out(w, cleanJunk(req.IDs))
	})
	api("/api/startup", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var req struct {
				ID string
				On bool
			}
			read(r, &req)
			if err := setStartup(req.ID, req.On); err != nil {
				out(w, map[string]string{"error": err.Error()})
				return
			}
		}
		out(w, startupItems())
	})
	api("/api/procs", func(w http.ResponseWriter, r *http.Request) { out(w, processes()) })
	api("/api/procs/end", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Name string }
		read(r, &req)
		if err := endProcess(req.Name); err != nil {
			out(w, map[string]string{"error": err.Error()})
			return
		}
		out(w, map[string]bool{"ok": true})
	})
	api("/api/big", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ MinMB int64 }
		read(r, &req)
		if req.MinMB <= 0 {
			req.MinMB = 200
		}
		out(w, map[string]any{"roots": userRoots(), "files": bigFiles(userRoots(), req.MinMB<<20, 60)})
	})
	api("/api/big/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		read(r, &req)
		if err := deleteFile(req.Path); err != nil {
			out(w, map[string]string{"error": err.Error()})
			return
		}
		out(w, map[string]bool{"ok": true})
	})
	api("/api/reveal", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		read(r, &req)
		if _, err := os.Stat(req.Path); err == nil {
			revealPath(req.Path)
		}
		out(w, map[string]bool{"ok": true})
	})
	api("/api/apps", func(w http.ResponseWriter, r *http.Request) { out(w, myApps()) })
	api("/api/apps/", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Name, Backup string }
		read(r, &req)
		act := strings.TrimPrefix(r.URL.Path, "/api/apps/")
		a.mu.Lock()
		if a.busy[req.Name] {
			a.mu.Unlock()
			out(w, []RepairStep{{"busy", false, ""}})
			return
		}
		a.busy[req.Name] = true
		a.mu.Unlock()
		defer func() { a.mu.Lock(); delete(a.busy, req.Name); a.mu.Unlock() }()
		switch act {
		case "repair":
			out(w, repair(req.Name))
		case "reset":
			out(w, resetSettings(req.Name))
		case "restore":
			out(w, restoreSettings(req.Name, req.Backup))
		case "reinstall":
			out(w, reinstall(req.Name))
		case "launch":
			ap, err := findApp(req.Name)
			if err == nil {
				err = launch(ap.Exe)
			}
			out(w, []RepairStep{{"launch", err == nil, errText(err)}})
		case "folder":
			if ap, err := findApp(req.Name); err == nil {
				d := ap.Dir
				if d == "" && len(ap.Data) > 0 {
					d = ap.Data[0]
				}
				if d != "" {
					revealPath(d)
				}
			}
			out(w, []RepairStep{})
		default:
			http.NotFound(w, r)
		}
	})
	api("/api/tools", func(w http.ResponseWriter, r *http.Request) { out(w, tools()) })
	api("/api/tools/run", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ ID string }
		read(r, &req)
		txt, err := runTool(req.ID)
		out(w, map[string]any{"ok": err == nil, "out": txt, "error": errText(err)})
	})
	api("/api/power", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var req struct{ ID string }
			read(r, &req)
			setPowerPlan(req.ID)
		}
		out(w, powerPlans())
	})
	api("/api/net", func(w http.ResponseWriter, r *http.Request) { out(w, netTest()) })
	api("/api/", func(w http.ResponseWriter, r *http.Request) {
		if a.extra != nil && a.extra(w, r) {
			return
		}
		http.NotFound(w, r)
	})
	return mux
}

func runtimeCores() int { return runtime.NumCPU() }

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// httpWrap lets the Mac / Linux version notice when its window has been closed
var httpWrap = func(h http.Handler) http.Handler { return h }

func (a *App) serve() (string, error) {
	b := make([]byte, 16)
	rand.Read(b)
	a.token = hex.EncodeToString(b)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	go http.Serve(ln, httpWrap(a.handler()))
	return "http://" + ln.Addr().String() + "/#" + a.token, nil
}
