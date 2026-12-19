package main

import (
	"io/fs"
	"regexp"
	"strings"
	"sync"
)

// appVersion is set by the release build (-X main.appVersion=v1.2.3)
var appVersion = "1.0.0"

func init() { appVersion = strings.TrimPrefix(appVersion, "v") }

const (
	updateRepo = "Vakajank-cy/servisas"
	storeURL   = "https://vakajank-cy.github.io/vakajank-cy-github-io/store/apps.json"
	publisher  = "Vakaris Jonas Jankauskas"
)

var (
	assetRx  = regexp.MustCompile(`(?i)^Servisas\.exe$`)
	upd      UpdateInfo
	updateMu sync.Mutex
)

func fsSub(f fs.FS, dir string) (fs.FS, error) { return fs.Sub(f, dir) }
