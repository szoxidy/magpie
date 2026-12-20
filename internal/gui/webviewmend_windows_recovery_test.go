//go:build windows && !nogui

package gui

import (
	"bytes"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func TestMendSkipsReloadForHiddenWindow(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })

	w := &application.WebviewWindow{}
	(&host{main: w}).mend(w, mendReload)

	if !strings.Contains(logs.String(), "reload skipped while window is hidden") {
		t.Fatalf("hidden reload was not skipped: %q", logs.String())
	}
}

func TestRemakeWindowDetachesAndDeduplicatesSharedBrowserFailure(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })

	app := application.New(application.Options{Name: "magpie webview mend recovery regression"})
	h := &host{app: app}
	main := &application.WebviewWindow{}
	panel := &application.WebviewWindow{}
	h.main = main
	h.panel = panel
	result := make(chan error, 1)
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go func() {
			firstDone := make(chan struct{})
			go func() {
				h.remakeWindow(main)
				close(firstDone)
			}()
			deadline := time.Now().Add(2 * time.Second)
			for !application.InvokeSyncWithResult(func() bool { return h.main == nil && h.panel == nil }) {
				if time.Now().After(deadline) {
					result <- fmt.Errorf("remake did not detach both windows")
					app.Quit()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			h.remakeWindow(panel)
			<-firstDone
			if h.main != nil || h.panel != nil {
				result <- fmt.Errorf("windows left after remake: main=%p panel=%p", h.main, h.panel)
			} else if !strings.Contains(logs.String(), "making the window again already in progress") {
				result <- fmt.Errorf("duplicate remake was not logged: %q", logs.String())
			} else {
				result <- nil
			}
			app.Quit()
		}()
	})
	if err := app.Run(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}
