//go:build windowtest

package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ebitengine/purego/objc"
)

// testWindow lets the automatic Mac check drive the window: it runs a script in
// the page and prints what the page reports. It is not part of the released app.
func testWindow(w *window) {
	quit := w.message
	w.message = func(m string) {
		fmt.Println("PAGE", m)
		quit(m)
	}
	if f := os.Getenv("CHECK_FILE"); f != "" {
		w.files = func(bool) objc.ID {
			return send(class("NSArray"), "arrayWithObject:", send(class("NSURL"), "fileURLWithPath:", nsString(f)))
		}
	}
	js, err := os.ReadFile(os.Getenv("CHECK_SCRIPT"))
	if err != nil {
		return
	}
	text := send(nsString(string(js)), "retain")
	run := func() {
		time.Sleep(6 * time.Second)
		send(w.delegate, "performSelectorOnMainThread:withObject:waitUntilDone:", sel("goblinScript:"), text, false)
	}
	print := w.message
	w.message = func(m string) {
		print(m)
		if strings.HasPrefix(m, "again") { // the page is about to load afresh
			go run()
		}
	}
	go run()
}
