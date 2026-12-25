package main

import (
	"log"
	"net/url"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The Mac window: a normal app window around the system's own web view. It
// calls Apple's frameworks through purego, so the app still builds without a Mac.

func init() { runtime.LockOSThread() } // macOS wants windows on the first thread

type point struct{ X, Y float64 }
type size struct{ W, H float64 }
type rect struct {
	Origin point
	Size   size
}

func sel(name string) objc.SEL                       { return objc.RegisterName(name) }
func class(name string) objc.ID                      { return objc.ID(objc.GetClass(name)) }
func send(id objc.ID, name string, a ...any) objc.ID { return id.Send(sel(name), a...) }
func create(name string) objc.ID                     { return send(send(class(name), "alloc"), "init") }
func nsString(s string) objc.ID                      { return send(class("NSString"), "stringWithUTF8String:", s) }
func goString(id objc.ID) string {
	if id == 0 {
		return ""
	}
	return objc.Send[string](id, sel("UTF8String"))
}

// answer calls a block that macOS handed over. The code to run is the third
// word of a block, see https://clang.llvm.org/docs/Block-ABI-Apple.html
func answer(b objc.Block, value uintptr) {
	start := *(*unsafe.Pointer)(unsafe.Pointer(&b))
	code := *(*uintptr)(unsafe.Add(start, 16))
	purego.SyscallN(code, uintptr(b), value)
}

type window struct {
	dir      string
	mu       sync.Mutex
	address  string // the background app this window shows
	view     objc.ID
	delegate objc.ID
	message  func(string) // what the page says to its window
	files    func(multiple bool) objc.ID
}

// showWindow runs the app until its window is closed.
func showWindow(dir, address string) error {
	for _, f := range []string{"Cocoa", "WebKit"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+f+".framework/"+f, purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
			return err
		}
	}
	create("NSAutoreleasePool")
	w := &window{dir: dir, address: address, files: chooseFiles}
	app := send(class("NSApplication"), "sharedApplication")
	w.message = func(m string) {
		if m == "quit" {
			send(app, "terminate:", objc.ID(0))
		}
	}
	send(app, "setActivationPolicy:", 0)
	if err := w.makeDelegate(); err != nil {
		return err
	}
	send(app, "setDelegate:", w.delegate)
	send(app, "setMainMenu:", mainMenu(app))

	config := create("WKWebViewConfiguration")
	send(config, "setWebsiteDataStore:", send(class("WKWebsiteDataStore"), "nonPersistentDataStore"))
	send(send(config, "userContentController"), "addScriptMessageHandler:name:", w.delegate, nsString("goblin"))
	frame := rect{Size: size{1120, 800}}
	w.view = send(send(class("WKWebView"), "alloc"), "initWithFrame:configuration:", frame, config)
	send(w.view, "setNavigationDelegate:", w.delegate)
	send(w.view, "setUIDelegate:", w.delegate)

	const titled, closable, miniaturizable, resizable, buffered = 1, 2, 4, 8, 2
	win := send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:", frame, uint(titled|closable|miniaturizable|resizable), uint(buffered), false)
	send(win, "setReleasedWhenClosed:", false)
	send(win, "setTitle:", nsString(appName))
	send(win, "setContentMinSize:", size{380, 480})
	send(win, "setContentView:", w.view)
	send(win, "center")
	send(win, "setFrameAutosaveName:", nsString("main"))
	send(win, "makeKeyAndOrderFront:", objc.ID(0))
	send(app, "activateIgnoringOtherApps:", true)
	w.load()
	go w.keepAwake()
	testWindow(w)
	send(app, "run")
	return nil
}

func (w *window) current() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.address
}

// load must run on the first thread.
func (w *window) load() {
	u := send(class("NSURL"), "URLWithString:", nsString(w.current()))
	send(w.view, "loadRequest:", send(class("NSURLRequest"), "requestWithURL:", u))
}

// revive starts the background app again if it has gone, and shows it.
func (w *window) revive() {
	address := findRunning(w.dir)
	if address != "" && address == w.current() {
		return
	}
	if address == "" {
		var err error
		if address, err = launch(w.dir); err != nil {
			log.Print("window: ", err)
			return
		}
	}
	w.mu.Lock()
	w.address = address
	w.mu.Unlock()
	send(w.delegate, "performSelectorOnMainThread:withObject:waitUntilDone:", sel("goblinLoad:"), objc.ID(0), false)
}

// keepAwake stops the background app from closing itself while this window is
// open, even when the Mac slows down a hidden page.
func (w *window) keepAwake() {
	for range time.Tick(time.Minute) {
		touch(w.dir)
	}
}

func (w *window) makeDelegate() error {
	c, err := objc.RegisterClass("GoblinDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("applicationShouldTerminateAfterLastWindowClosed:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) bool { return true }},
		{Cmd: sel("applicationDidBecomeActive:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { go w.revive() }},
		{Cmd: sel("goblinLoad:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { w.load() }},
		{Cmd: sel("goblinScript:"), Fn: func(_ objc.ID, _ objc.SEL, js objc.ID) {
			send(w.view, "evaluateJavaScript:completionHandler:", js, objc.ID(0))
		}},
		{Cmd: sel("webViewWebContentProcessDidTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { w.load() }},
		{Cmd: sel("userContentController:didReceiveScriptMessage:"), Fn: func(_ objc.ID, _ objc.SEL, _, m objc.ID) {
			w.message(goString(send(send(m, "body"), "description")))
		}},
		{Cmd: sel("webView:decidePolicyForNavigationAction:decisionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _, action objc.ID, decide objc.Block) {
			allow := 1
			if target := goString(send(send(send(action, "request"), "URL"), "absoluteString")); !w.own(target) {
				allow = 0
				openLink(target)
			}
			answer(decide, uintptr(allow))
		}},
		{Cmd: sel("webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:"), Fn: func(_ objc.ID, _ objc.SEL, _, _, action, _ objc.ID) objc.ID {
			openLink(goString(send(send(send(action, "request"), "URL"), "absoluteString")))
			return 0
		}},
		{Cmd: sel("webView:runOpenPanelWithParameters:initiatedByFrame:completionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _, params, _ objc.ID, done objc.Block) {
			answer(done, uintptr(w.files(objc.Send[bool](params, sel("allowsMultipleSelection")))))
		}},
	})
	if err == nil {
		w.delegate = send(send(objc.ID(c), "alloc"), "init")
	}
	return err
}

// own reports if an address is this app's own page. Everything else opens in the browser.
func (w *window) own(target string) bool {
	u, err := url.Parse(target)
	mine, _ := url.Parse(w.current())
	return err == nil && (u.Scheme == "about" || u.Scheme == "blob" || u.Scheme == "http" && u.Host == mine.Host)
}

func openLink(target string) {
	if u, err := url.Parse(target); err == nil && (u.Scheme == "https" || u.Scheme == "http" || u.Scheme == "mailto") {
		go openTarget(target)
	}
}

// chooseFiles shows the Mac's own file picker. It gives nil when cancelled.
func chooseFiles(multiple bool) objc.ID {
	panel := send(class("NSOpenPanel"), "openPanel")
	send(panel, "setAllowsMultipleSelection:", multiple)
	if objc.Send[int](panel, sel("runModal")) != 1 {
		return 0
	}
	return send(panel, "URLs")
}

// mainMenu gives the app its menus. Without an Edit menu, copy and paste keys do nothing.
func mainMenu(app objc.ID) objc.ID {
	bar := create("NSMenu")
	add := func(title string, items ...[3]string) objc.ID {
		m := send(send(class("NSMenu"), "alloc"), "initWithTitle:", nsString(title))
		for _, i := range items {
			if i[0] == "" {
				send(m, "addItem:", send(class("NSMenuItem"), "separatorItem"))
				continue
			}
			send(m, "addItemWithTitle:action:keyEquivalent:", nsString(i[0]), sel(i[1]), nsString(i[2]))
		}
		holder := create("NSMenuItem")
		send(holder, "setSubmenu:", m)
		send(bar, "addItem:", holder)
		return m
	}
	add(appName, [3]string{"About " + appName, "orderFrontStandardAboutPanel:"}, [3]string{},
		[3]string{"Hide " + appName, "hide:", "h"}, [3]string{"Show All", "unhideAllApplications:"}, [3]string{}, [3]string{"Quit " + appName, "terminate:", "q"})
	// A capital letter means that Shift is held too.
	add("Edit", [3]string{"Undo", "undo:", "z"}, [3]string{"Redo", "redo:", "Z"}, [3]string{}, [3]string{"Cut", "cut:", "x"}, [3]string{"Copy", "copy:", "c"},
		[3]string{"Paste", "paste:", "v"}, [3]string{"Select All", "selectAll:", "a"})
	send(app, "setWindowsMenu:", add("Window", [3]string{"Minimize", "performMiniaturize:", "m"}, [3]string{"Zoom", "performZoom:"},
		[3]string{"Enter Full Screen", "toggleFullScreen:"}, [3]string{}, [3]string{"Close", "performClose:", "w"}))
	return bar
}

func hasWindow() bool { return os.Getenv("LOCALAI_BROWSER") == "" }
