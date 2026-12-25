// Desk Goblin: one click to a private AI assistant that runs on this computer.
//
// Opening the app starts a small background process that serves the page,
// manages the AI engine and shuts itself down when it is no longer used. On a
// Mac the page has its own window; elsewhere it opens in the browser.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const appName = "Desk Goblin"

var version = "dev"

// running is written by the background process so later launches can find it.
type running struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

// dataDir keeps the folder name from when the app was called My Local AI, so
// updating never loses chats or downloaded models.
func dataDir() string {
	if d := os.Getenv("LOCALAI_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "MyLocalAI")
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "MyLocalAI")
		}
	}
	return filepath.Join(home, ".local", "share", "MyLocalAI")
}

func main() {
	dir := dataDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fatal("Could not create the app folder: " + err.Error())
	}
	if len(os.Args) > 1 && os.Args[1] == "--serve" {
		serve(dir)
		return
	}
	url, err := launch(dir)
	if err != nil {
		fatal(err.Error())
	}
	if os.Getenv("LOCALAI_NO_BROWSER") != "" {
		fmt.Println(url)
		return
	}
	if hasWindow() {
		err := showWindow(dir, url)
		if err == nil {
			return
		}
		log.Print("window: ", err) // the browser still works
	}
	if err := openTarget(url); err != nil {
		fatal("Open this address in your browser: " + url)
	}
}

// launch finds the background app, or starts it, and gives its address.
func launch(dir string) (string, error) {
	url := findRunning(dir)
	if url != "" && !replaceOld(dir) {
		return url, nil
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(self, "--serve")
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("could not start: %w", err)
	}
	go cmd.Wait()
	for i := 0; i < 100; i++ {
		time.Sleep(100 * time.Millisecond)
		if url = findRunning(dir); url != "" {
			return url, nil
		}
	}
	return "", errors.New("the app did not start. Details are in " + filepath.Join(dir, "log.txt"))
}

// request asks the background app something and gives the version it reports.
func request(r running, method, path string) (string, error) {
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", r.Port, path), strings.NewReader("{}"))
	req.Header.Set("Cookie", cookieName+"="+r.Token)
	res, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var s struct{ Version string }
	json.NewDecoder(res.Body).Decode(&s)
	return s.Version, nil
}

// touch tells the background app that its window is still open.
func touch(dir string) {
	var r running
	if readJSON(filepath.Join(dir, "running.json"), &r) == nil {
		request(r, "GET", "/api/state")
	}
}

// replaceOld closes a different version that is still running in the
// background, so that opening a new version really opens the new one.
func replaceOld(dir string) bool {
	var r running
	if readJSON(filepath.Join(dir, "running.json"), &r) != nil {
		return false
	}
	if v, err := request(r, "GET", "/api/state"); err != nil || v == "" || v == version {
		return false
	}
	request(r, "POST", "/api/quit")
	for i := 0; i < 100; i++ {
		if unlock, err := lockFile(filepath.Join(dir, "lock")); err == nil {
			unlock()
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	alert(msg)
	os.Exit(1)
}

func findRunning(dir string) string {
	var r running
	if readJSON(filepath.Join(dir, "running.json"), &r) != nil {
		return ""
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", r.Port)
	req, _ := http.NewRequest("GET", base+"/api/ping", nil)
	req.Header.Set("Cookie", cookieName+"="+r.Token)
	res, err := (&http.Client{Timeout: time.Second, Transport: &http.Transport{}}).Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 100))
	if res.StatusCode != 200 || !strings.Contains(string(b), "mylocalai") {
		return ""
	}
	return base + "/?t=" + r.Token
}

func serve(dir string) {
	logPath := filepath.Join(dir, "log.txt")
	if st, err := os.Stat(logPath); err == nil && st.Size() > 5<<20 {
		os.Rename(logPath, logPath+".old")
	}
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(f)
	}
	// Two quick double-clicks must not start two copies.
	unlock, err := lockFile(filepath.Join(dir, "lock"))
	if err != nil {
		log.Print("already running: ", err)
		return
	}
	defer unlock()

	ln, err := net.Listen("tcp", "127.0.0.1:47811")
	if err != nil {
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			log.Fatal(err)
		}
	}
	tok := make([]byte, 24)
	rand.Read(tok)
	r := running{Port: ln.Addr().(*net.TCPAddr).Port, Token: hex.EncodeToString(tok)}
	app := newApp(dir, r)
	srv := &http.Server{Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second}
	if err := writeJSON(filepath.Join(dir, "running.json"), r); err != nil {
		log.Fatal(err)
	}
	go app.look(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.wake = cancel
	go app.start(ctx)
	go app.watchIdle()
	go app.watchReminders()
	go func() {
		<-app.quit
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
		srv.Close()
	}()
	log.Printf("%s %s listening on port %d", appName, version, r.Port)
	srv.Serve(ln)
	app.engine.stop()
	os.Remove(filepath.Join(dir, "running.json"))
	log.Print("closed")
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// writeJSON replaces the file in one step, so a crash never leaves half a file.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
