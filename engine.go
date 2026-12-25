package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// The engine is Ollama (MIT licence), downloaded from its official releases
// and kept inside this app's own folder, apart from any other copy.
var releaseBase = "https://github.com/ollama/ollama/releases"

// Used when the newest release can't be looked up or doesn't install.
const fallbackEngine = "v0.40.9"

type Engine struct {
	dir  string
	mu   sync.Mutex
	cmd  *exec.Cmd
	pid  int
	base string
}

type engineRun struct {
	PID  int    `json:"pid"`
	Port int    `json:"port"`
	Bin  string `json:"bin"`
}

func (e *Engine) root() string { return filepath.Join(e.dir, "engine") }

func (e *Engine) binary() string {
	if b := os.Getenv("LOCALAI_ENGINE"); b != "" {
		return b
	}
	name := "ollama"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, p := range []string{filepath.Join(e.root(), name), filepath.Join(e.root(), "bin", name)} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	var shared string
	if readJSON(e.sharedFile(), &shared) == nil {
		if st, err := os.Stat(shared); err == nil && !st.IsDir() {
			return shared
		}
	}
	return ""
}

// sharedFile names an Ollama that was already on the computer, when one is used.
func (e *Engine) sharedFile() string { return filepath.Join(e.dir, "shared-engine.json") }

func engineAsset() string {
	switch runtime.GOOS {
	case "darwin":
		return "ollama-darwin.tgz"
	case "windows":
		return "ollama-windows-" + runtime.GOARCH + ".zip"
	}
	return "ollama-linux-" + runtime.GOARCH + ".tar.zst"
}

func latestEngine(ctx context.Context) (string, error) {
	c := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequestWithContext(ctx, "GET", releaseBase+"/latest", nil)
	res, err := c.Do(req)
	if err != nil {
		return "", err
	}
	res.Body.Close()
	_, tag, ok := strings.Cut(res.Header.Get("Location"), "/tag/")
	if !ok || strings.ContainsAny(tag, "/?#") {
		return "", errors.New("could not find the newest engine version")
	}
	return tag, nil
}

// install downloads, verifies and unpacks the engine. progress gets bytes done and total.
func (e *Engine) install(ctx context.Context, progress func(done, total int64)) error {
	if e.binary() != "" {
		return nil
	}
	if p := installedEngine(ctx); p != "" && !exists(e.sharedFile()+".failed") {
		return writeJSON(e.sharedFile(), p)
	}
	tags := []string{fallbackEngine}
	if t, err := latestEngine(ctx); err == nil && t != fallbackEngine {
		tags = []string{t, fallbackEngine}
	}
	var err error
	for _, tag := range tags {
		if err = e.installVersion(ctx, tag, progress); err == nil || ctx.Err() != nil {
			return err
		}
		log.Printf("engine %s: %v", tag, err)
	}
	return err
}

func (e *Engine) installVersion(ctx context.Context, tag string, progress func(done, total int64)) error {
	asset := engineAsset()
	want, err := checksum(ctx, releaseBase+"/download/"+tag+"/sha256sum.txt", asset)
	if err != nil {
		return err
	}
	file := filepath.Join(e.dir, "downloads", tag+"-"+asset)
	if err := download(ctx, releaseBase+"/download/"+tag+"/"+asset, file, want, progress); err != nil {
		return err
	}
	tmp := e.root() + ".new"
	os.RemoveAll(tmp)
	if err := extract(file, tmp); err != nil {
		os.RemoveAll(tmp)
		os.Remove(file)
		return fmt.Errorf("unpacking the engine: %w", err)
	}
	os.RemoveAll(e.root())
	if err := os.Rename(tmp, e.root()); err != nil {
		return err
	}
	os.Remove(file)
	if e.binary() == "" {
		os.RemoveAll(e.root())
		return errors.New("the engine download did not contain the engine")
	}
	return nil
}

func checksum(ctx context.Context, url, asset string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("engine checksums: %s", res.Status)
	}
	s := bufio.NewScanner(io.LimitReader(res.Body, 1<<20))
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) == 2 && strings.TrimPrefix(strings.TrimPrefix(f[1], "*"), "./") == asset && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", errors.New("no checksum is published for " + asset)
}

// download resumes a partial file and retries dropped connections.
func download(ctx context.Context, url, dest, sha string, progress func(done, total int64)) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	part := dest + ".part"
	var err error
	for try := 0; try < 8; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retryWait(try)):
			}
		}
		var permanent bool
		if permanent, err = fetchPart(ctx, url, part, progress); err == nil {
			break
		}
		if permanent || ctx.Err() != nil {
			return err
		}
		log.Printf("download interrupted: %v", err)
	}
	if err != nil {
		return err
	}
	f, err := os.Open(part)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sha {
		os.Remove(part)
		return errors.New("the engine download was damaged, please try again")
	}
	return os.Rename(part, dest)
}

var retryWait = func(try int) time.Duration { return time.Duration(min(try*3, 15)) * time.Second }

func fetchPart(ctx context.Context, url, part string, progress func(done, total int64)) (permanent bool, err error) {
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return true, err
	}
	defer f.Close()
	have, _ := f.Seek(0, io.SeekEnd)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK: // the server ignored the range, start over
		have = 0
		if err := f.Truncate(0); err != nil {
			return true, err
		}
		f.Seek(0, io.SeekStart)
	case http.StatusPartialContent:
	case http.StatusRequestedRangeNotSatisfiable: // already complete, the checksum decides
		return false, nil
	default:
		return res.StatusCode < 500 && res.StatusCode != 429, fmt.Errorf("download failed: %s", res.Status)
	}
	total := have + res.ContentLength
	// A connection that goes quiet for a minute is dropped and resumed.
	stall := time.AfterFunc(time.Minute, cancel)
	defer stall.Stop()
	buf := make([]byte, 256<<10)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			stall.Reset(time.Minute)
			if _, err := f.Write(buf[:n]); err != nil {
				return true, err
			}
			have += int64(n)
			progress(have, total)
		}
		if rerr == io.EOF {
			return false, nil
		}
		if rerr != nil {
			return false, rerr
		}
	}
}

func extract(file, dest string) error {
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return err
	}
	if strings.HasSuffix(file, ".zip") {
		return unzip(file, dest)
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader
	if strings.HasSuffix(file, ".zst") {
		z, err := zstd.NewReader(f)
		if err != nil {
			return err
		}
		defer z.Close()
		r = z
	} else {
		z, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer z.Close()
		r = z
	}
	// os.Root refuses any path or link that leads outside dest.
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	for tr := tar.NewReader(r); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(filepath.FromSlash(h.Name))
		if name == "." {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o755)
		case tar.TypeReg:
			err = writeFile(root, name, tr, h.FileInfo().Mode().Perm())
		case tar.TypeSymlink, tar.TypeLink:
			root.MkdirAll(filepath.Dir(name), 0o755)
			if h.Typeflag == tar.TypeLink {
				err = root.Link(filepath.Clean(h.Linkname), name)
			} else if filepath.IsLocal(filepath.Join(filepath.Dir(name), h.Linkname)) && !filepath.IsAbs(h.Linkname) {
				err = root.Symlink(h.Linkname, name)
			} else {
				err = errors.New("unsafe link " + h.Name)
			}
		}
		if err != nil {
			return err
		}
	}
}

func writeFile(root *os.Root, name string, r io.Reader, mode os.FileMode) error {
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode|0o600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func unzip(file, dest string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, zf := range z.File {
		name := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(zf.Name, `\`, "/")))
		if zf.FileInfo().IsDir() {
			if err := root.MkdirAll(name, 0o755); err != nil {
				return err
			}
			continue
		}
		r, err := zf.Open()
		if err != nil {
			return err
		}
		err = writeFile(root, name, r, 0o755)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) runFile() string { return filepath.Join(e.dir, "engine.json") }

func (e *Engine) healthy(base string) bool {
	res, err := (&http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}}).Get(base + "/api/version")
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == 200
}

// ensure starts the engine if it isn't answering.
func (e *Engine) ensure(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.base != "" && e.healthy(e.base) {
		return nil
	}
	bin := e.binary()
	if bin == "" {
		return errors.New("the AI engine is not installed")
	}
	// Take over an engine left behind by a crash rather than running two.
	var old engineRun
	if e.base == "" && readJSON(e.runFile(), &old) == nil && old.Bin == bin {
		if base := fmt.Sprintf("http://127.0.0.1:%d", old.Port); e.healthy(base) {
			e.base, e.pid = base, old.PID
			return nil
		}
	}
	e.stopLocked()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	cmd := exec.Command(bin, "serve")
	hideWindow(cmd)
	cmd.Dir = e.dir
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("OLLAMA_HOST=127.0.0.1:%d", port),
		"OLLAMA_MODELS="+filepath.Join(e.dir, "models"),
		"OLLAMA_NO_CLOUD=1", // everything stays on this computer
		"OLLAMA_KEEP_ALIVE=30m",
		"OLLAMA_NUM_PARALLEL=1",
		"OLLAMA_MAX_LOADED_MODELS=1",
		"NO_PROXY=127.0.0.1,localhost,"+os.Getenv("NO_PROXY"),
	)
	out, err := os.Create(filepath.Join(e.dir, "engine-log.txt"))
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = out, out
	err = cmd.Start()
	out.Close()
	if err != nil {
		return fmt.Errorf("starting the AI engine: %w", err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	e.pid = cmd.Process.Pid
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); {
		if e.healthy(base) {
			e.base = base
			writeJSON(e.runFile(), engineRun{e.pid, port, bin})
			return nil
		}
		select {
		case <-exited:
			return errors.New("the AI engine closed unexpectedly. Details are in engine-log.txt")
		case <-ctx.Done():
			e.stopLocked()
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	e.stopLocked()
	return errors.New("the AI engine took too long to start")
}

func (e *Engine) url() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.base
}

func (e *Engine) stop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	var old engineRun // left running by a crash
	if e.pid == 0 && e.base == "" && readJSON(e.runFile(), &old) == nil && old.Bin == e.binary() {
		if base := fmt.Sprintf("http://127.0.0.1:%d", old.Port); e.healthy(base) {
			e.pid, e.base = old.PID, base
		}
	}
	e.stopLocked()
}

func (e *Engine) stopLocked() {
	if e.pid == 0 {
		return
	}
	killTree(e.pid)
	for i := 0; i < 30 && e.base != "" && e.healthy(e.base); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	forceKillTree(e.pid)
	e.pid, e.base = 0, ""
	os.Remove(e.runFile())
}
