package main

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// SERVISAS_SERVE=1 go test -run TestServe: runs the page for a browser test.
func TestServe(t *testing.T) {
	if os.Getenv("SERVISAS_SERVE") == "" {
		t.Skip()
	}
	app = &App{}
	app.load()
	app.extra = extraAPI
	url, err := app.serve()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("URL", url)
	os.WriteFile(os.Getenv("SERVISAS_SERVE"), []byte(url), 0o644)
	time.Sleep(3 * time.Minute)
}

func TestJunkAndApps(t *testing.T) {
	j := scanJunk()
	if len(j) == 0 {
		t.Fatal("no junk kinds")
	}
	_ = myApps()
	if len(tools()) == 0 {
		t.Fatal("no tools")
	}
}
