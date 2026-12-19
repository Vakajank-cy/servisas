//go:build !windows

package main

// Servisas on a Mac or Linux computer: the same page in its own window.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var app *App

var lt = strings.HasPrefix(strings.ToLower(os.Getenv("LANG")), "lt")

func setLang(l string) { lt = l == "lt" }

func L(ltText, en string) string {
	if lt {
		return ltText
	}
	return en
}

func main() {
	cleanupOldUpdate()
	app = &App{}
	app.load()
	lang := "en"
	if v := strings.ToLower(os.Getenv("LANG")); strings.HasPrefix(v, "lt") {
		lang = "lt"
	} else if strings.HasPrefix(v, "ru") || strings.HasPrefix(v, "uk") || strings.HasPrefix(v, "be") {
		lang = "ru"
	}
	if app.set.Lang != "" {
		lang = app.set.Lang
	}
	setLang(lang)
	app.extra = extraAPI
	url, err := app.serve()
	if err != nil {
		os.Stderr.WriteString("Servisas: " + err.Error() + "\n")
		os.Exit(1)
	}
	go updateLoop()
	closed := openAppWindow(strings.Replace(url, "/#", "/?lang="+lang+"#", 1), filepath.Join(dataDir(), "window"), 1060, 760)
	<-closed
}

// Updating on a Mac or Linux: the newest version opens in the browser (the files are signed by the system there).
func extraAPI(w http.ResponseWriter, r *http.Request) bool {
	out := func(v any) { w.Header().Set("Content-Type", "application/json"); json.NewEncoder(w).Encode(v) }
	switch r.URL.Path {
	case "/api/update/check":
		info := checkForUpdate(updateRepo, appVersion, assetRx)
		updateMu.Lock()
		upd = info
		updateMu.Unlock()
		out(info)
	case "/api/update/install":
		updateMu.Lock()
		page := upd.Page
		updateMu.Unlock()
		if page == "" {
			page = "https://github.com/" + updateRepo + "/releases/latest"
		}
		openPath(page)
		out(map[string]bool{"ok": true})
	default:
		return false
	}
	return true
}

func updateLoop() {
	time.Sleep(20 * time.Second)
	for {
		info := checkForUpdate(updateRepo, appVersion, assetRx)
		if info.Error == "" {
			updateMu.Lock()
			upd = info
			updateMu.Unlock()
		}
		time.Sleep(12 * time.Hour)
	}
}
