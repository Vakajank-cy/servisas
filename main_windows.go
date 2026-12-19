package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
)

const className = "ServisasWindow"

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")

	pRegisterClassExW     = user32.NewProc("RegisterClassExW")
	pCreateWindowExW      = user32.NewProc("CreateWindowExW")
	pDefWindowProcW       = user32.NewProc("DefWindowProcW")
	pGetMessageW          = user32.NewProc("GetMessageW")
	pTranslateMessage     = user32.NewProc("TranslateMessage")
	pDispatchMessageW     = user32.NewProc("DispatchMessageW")
	pPostQuitMessage      = user32.NewProc("PostQuitMessage")
	pPostMessageW         = user32.NewProc("PostMessageW")
	pShowWindow           = user32.NewProc("ShowWindow")
	pSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	pFindWindowW          = user32.NewProc("FindWindowW")
	pLoadCursorW          = user32.NewProc("LoadCursorW")
	pGetDpiForWindow      = user32.NewProc("GetDpiForWindow")
	pGetClientRect        = user32.NewProc("GetClientRect")
	pSetWindowPos         = user32.NewProc("SetWindowPos")
	pSetProcessDpiAware   = user32.NewProc("SetProcessDpiAwarenessContext")
	pMessageBoxW          = user32.NewProc("MessageBoxW")
	pFlashWindow          = user32.NewProc("FlashWindow")
	pSendMessageW         = user32.NewProc("SendMessageW")
	pCreateIconFromRes    = user32.NewProc("CreateIconFromResourceEx")
	pCreateMutexW         = kernel32.NewProc("CreateMutexW")
	pGetModuleHandleW     = kernel32.NewProc("GetModuleHandleW")
	pGetUserDefaultUILang = kernel32.NewProc("GetUserDefaultUILanguage")
	pShellExecuteW        = shell32.NewProc("ShellExecuteW")
	pSHBrowseForFolderW   = shell32.NewProc("SHBrowseForFolderW")
	pSHGetPathFromIDListW = shell32.NewProc("SHGetPathFromIDListW")
	pCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
	pDwmSetWindowAttr     = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	wmDestroy = 0x0002
	wmMove    = 0x0003
	wmSize    = 0x0005
	wmClose   = 0x0010
	wmDpi     = 0x02E0
	wmRun     = 0x8000 + 2
	swShow    = 5
	swRestore = 9
)

type wndClassEx struct {
	Size, Style                        uint32
	WndProc                            uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	IconSm                             uintptr
}

type msgT struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
}

var (
	hwnd    uintptr
	web     *edge.Chromium
	lt      bool
	queueMu sync.Mutex
	queue   []func()
	app     *App
)

func init() { runtime.LockOSThread() }

//go:embed icon16.png icon24.png icon32.png icon48.png icon64.png
var iconFiles embed.FS

func makeIcon(size int) uintptr {
	b, err := iconFiles.ReadFile(fmt.Sprintf("icon%d.png", size))
	if err != nil || len(b) == 0 {
		return 0
	}
	h, _, _ := pCreateIconFromRes.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 1, 0x00030000, uintptr(size), uintptr(size), 0)
	return h
}

func u16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func L(ltText, en string) string {
	if lt {
		return ltText
	}
	return en
}

func onUI(f func()) {
	queueMu.Lock()
	queue = append(queue, f)
	queueMu.Unlock()
	pPostMessageW.Call(hwnd, wmRun, 0, 0)
}

func messageBox(text string) {
	pMessageBoxW.Call(hwnd, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16("Servisas"))), 0x40)
}

func openPath(p string) {
	pShellExecuteW.Call(0, uintptr(unsafe.Pointer(u16("open"))), uintptr(unsafe.Pointer(u16(p))), 0, 0, swShow)
}

func setLang(l string) { lt = l == "lt" }

func main() {
	r, _, _ := pGetUserDefaultUILang.Call()
	lt = r&0x3ff == 0x27
	lang := "en"
	switch r & 0x3ff {
	case 0x27:
		lang = "lt"
	case 0x19, 0x22, 0x23:
		lang = "ru"
	}
	cleanupOldUpdate()

	app = &App{}
	app.load()
	if app.set.Lang != "" {
		lang = app.set.Lang
	}
	setLang(lang)

	if _, _, e := pCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(u16("Local\\ServisasApp")))); e == windows.ERROR_ALREADY_EXISTS {
		if h, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(u16(className))), 0); h != 0 {
			pShowWindow.Call(h, swRestore)
			pSetForegroundWindow.Call(h)
		}
		return
	}
	pSetProcessDpiAware.Call(^uintptr(3))

	app.extra = extraAPI
	url, err := app.serve()
	if err != nil {
		messageBox("Servisas: " + err.Error())
		return
	}

	inst, _, _ := pGetModuleHandleW.Call(0)
	icon := makeIcon(32)
	cursor, _, _ := pLoadCursorW.Call(0, 32512)
	wc := wndClassEx{WndProc: syscall.NewCallback(wndProc), Instance: inst, Icon: icon, IconSm: makeIcon(16), Cursor: cursor, ClassName: u16(className)}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	hwnd, _, _ = pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(u16(className))), uintptr(unsafe.Pointer(u16("Servisas"))),
		0x00CF0000, 0x80000000, 0x80000000, 1060, 760, 0, 0, inst, 0)
	if dpi, _, _ := pGetDpiForWindow.Call(hwnd); dpi > 96 {
		pSetWindowPos.Call(hwnd, 0, 0, 0, uintptr(1060*dpi/96), uintptr(760*dpi/96), 0x0002|0x0004)
	}
	dark := uint32(1)
	pDwmSetWindowAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4)
	if dpi, _, _ := pGetDpiForWindow.Call(hwnd); dpi >= 120 {
		pSendMessageW.Call(hwnd, 0x0080, 1, makeIcon(48))
	}

	web = edge.NewChromium()
	web.DataPath = filepath.Join(os.Getenv("LOCALAPPDATA"), "Servisas", "WebView2")
	web.SetErrorCallback(func(error) {})
	if !web.Embed(hwnd) {
		messageBox(L("Servisui reikia „Microsoft Edge WebView2 Runtime“ (nemokamai iš microsoft.com).",
			"Servisas needs the “Microsoft Edge WebView2 Runtime” (free from microsoft.com)."))
		return
	}
	web.SetBackgroundColour(14, 16, 20, 255)
	if s, err := web.GetSettings(); err == nil {
		s.PutAreDefaultContextMenusEnabled(false)
		s.PutIsStatusBarEnabled(false)
		s.PutAreDevToolsEnabled(false)
	}
	web.Navigate(strings.Replace(url, "/#", "/?lang="+lang+"#", 1))
	pShowWindow.Call(hwnd, swShow)
	fitWeb()
	go updateLoop()

	var m msgT
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// fitWeb makes the page fill the window and follow the screen scale.
func fitWeb() {
	if web == nil || web.GetController() == nil {
		return
	}
	if dpi, _, _ := pGetDpiForWindow.Call(hwnd); dpi > 0 {
		if c3 := web.GetController().GetICoreWebView2Controller3(); c3 != nil {
			c3.Vtbl.PutRasterizationScale.Call(uintptr(unsafe.Pointer(c3)), uintptr(math.Float64bits(float64(dpi)/96)))
		}
	}
	web.Resize()
	web.Show()
	web.NotifyParentWindowPositionChanged()
}

func wndProc(h uintptr, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case wmSize:
		fitWeb()
		return 0
	case wmMove:
		if web != nil {
			web.NotifyParentWindowPositionChanged()
		}
		return 0
	case wmDpi:
		fitWeb()
	case wmRun:
		queueMu.Lock()
		q := queue
		queue = nil
		queueMu.Unlock()
		for _, f := range q {
			f()
		}
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(h, uintptr(msg), wp, lp)
	return r
}

// extraAPI: updating Servisas itself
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
		info := upd
		updateMu.Unlock()
		if !info.Newer {
			out(map[string]string{"error": "no update"})
			return true
		}
		if info.Asset == "" {
			openPath(info.Page)
			out(map[string]bool{"ok": true})
			return true
		}
		next, err := downloadUpdate(info.Asset, "Servisas.exe", nil)
		if err == nil {
			var self string
			if self, err = swapInUpdate(next); err == nil {
				out(map[string]bool{"ok": true})
				go func() { time.Sleep(400 * time.Millisecond); restartAfterUpdate(self, nil); os.Exit(0) }()
				return true
			}
		}
		out(map[string]string{"error": err.Error()})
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
