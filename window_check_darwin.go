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
		var x, y float64
		if n, _ := fmt.Sscanf(m, "click: %f %f", &x, &y); n == 2 {
			click(w, x, y)
		}
		if strings.HasPrefix(m, "again") { // the page is about to load afresh
			go run()
		}
	}
	go run()
}

// click presses the mouse in the window, because pages treat a real press
// differently from one made by a script.
func click(w *window, x, y float64) {
	win := send(w.view, "window")
	at := point{x, objc.Send[rect](w.view, sel("bounds")).Size.H - y}
	number := objc.Send[int](win, sel("windowNumber"))
	for _, kind := range []uint{1, 2} { // down, up
		e := send(class("NSEvent"), "mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
			kind, at, uint(0), float64(0), number, objc.ID(0), 0, 1, float32(1))
		send(send(class("NSApplication"), "sharedApplication"), "postEvent:atStart:", e, false)
	}
}
