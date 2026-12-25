package main

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Config struct {
	Model  string           `json:"model"`
	Speed  float64          `json:"speed"`
	Reused map[string]Model `json:"reused,omitempty"` // models that came from other apps
}

type Setup struct {
	Phase  string  `json:"phase"` // new, engine, model, test, ready, error
	Model  *Model  `json:"model,omitempty"`
	Done   int64   `json:"done"`
	Total  int64   `json:"total"`
	Rate   float64 `json:"rate"` // bytes per second
	Note   string  `json:"note,omitempty"`
	Error  string  `json:"error,omitempty"`
	Reused bool    `json:"reused"` // the model comes from another app
	Switch bool    `json:"switch"` // changing models on an app that already works
}

type App struct {
	dir    string
	run    running
	engine *Engine
	store  *Store
	quit   chan struct{}

	mu       sync.Mutex
	hw       Hardware
	pick     *Model
	pickErr  string
	found    *Found // nil while still looking
	reuse    *FoundModel
	cfg      Config
	setup    Setup
	cancel   context.CancelFunc
	wake     context.CancelFunc // stops start
	round    int                // goes up each time the person starts over
	confirms map[string]chan string
	lastSeen int // idle checks since the window last called in
	busy     atomic.Int32
	quitOnce sync.Once
}

func newApp(dir string, r running) *App {
	a := &App{dir: dir, run: r, engine: &Engine{dir: dir}, store: openStore(dir), quit: make(chan struct{}), confirms: map[string]chan string{}}
	a.setup.Phase = "new"
	readJSON(filepath.Join(dir, "config.json"), &a.cfg)
	a.scan()
	if a.cfg.Model != "" {
		a.setup.Phase = "starting"
	}
	return a
}

func (a *App) scan() {
	h := scanHardware(a.dir)
	m, err := pickModel(h)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hw, a.pick, a.pickErr = h, nil, h.Problem
	if err != nil && a.pickErr == "" {
		a.pickErr = err.Error()
	} else if err == nil {
		a.pick = &m
	}
	a.matchFound()
	if t := os.Getenv("LOCALAI_MODEL"); t != "" {
		c, _ := findModel(t)
		a.pick, a.pickErr, a.reuse = &c, "", nil
	}
}

// matchFound decides if a model that is already here beats a download. Call with mu held.
func (a *App) matchFound() {
	a.reuse = nil
	if a.found == nil || a.hw.Problem != "" {
		return
	}
	if a.reuse = bestFound(*a.found, a.pick); a.reuse != nil {
		a.pickErr = "" // no room is needed for a download
	}
}

// look scans for AI programs and models that are already installed.
func (a *App) look(ctx context.Context) {
	a.mu.Lock()
	h := a.hw
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	f := scanFound(ctx, h, filepath.Join(a.dir, "models"))
	log.Printf("already here: %d programs, %d models", len(f.Harnesses), len(f.Models))
	a.mu.Lock()
	a.found = &f
	a.mu.Unlock()
	a.scan()
}

// lookup finds a model in the list or among the reused ones. Call with mu held.
func (a *App) lookup(tag string) Model {
	if m, ok := a.cfg.Reused[tag]; ok {
		return m
	}
	m, _ := findModel(tag)
	return m
}

// start warms up an app that was set up earlier.
func (a *App) start(ctx context.Context) {
	if a.cfg.Model == "" {
		return
	}
	err := a.engine.ensure(ctx)
	if err == nil && !a.engine.hasModel(ctx, a.cfg.Model) {
		err = errors.New("the AI model is missing")
	}
	if ctx.Err() != nil {
		return // the person started over meanwhile
	}
	if err != nil {
		log.Print("start: ", err)
		a.set(func(s *Setup) {
			if s.Phase == "starting" {
				s.Phase, s.Error = "error", "Your AI needs a quick repair: "+err.Error()+"."
			}
		})
		return
	}
	a.mu.Lock()
	m := a.lookup(a.cfg.Model)
	if a.setup.Phase == "starting" {
		a.setup.Phase = "ready"
	}
	a.mu.Unlock()
	a.engine.chat(ctx, chatRequest{Model: m.Tag, Options: map[string]any{"num_ctx": m.Ctx}}, func(chatChunk) error { return nil })
}

func (a *App) set(f func(*Setup)) {
	a.mu.Lock()
	f(&a.setup)
	a.mu.Unlock()
}

// beginSetup is the one button. An empty tag means "choose for me".
// A tag names a model from the list, and an id one that was found here.
func (a *App) beginSetup(tag, id string) error {
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		return nil // already going
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.mu.Unlock()
	auto := tag == "" && id == ""
	if a.looking() {
		a.look(ctx)
	}
	if auto {
		a.scan() // memory and disk may have changed since the app opened
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.pick
	src := a.reuse
	if id != "" {
		src = nil
		for i, f := range a.found.Models {
			if f.ID == id && f.Why == "" {
				src = &a.found.Models[i]
			}
		}
		if src == nil {
			a.cancel = nil
			return errors.New("that model is no longer there. Scan again")
		}
	}
	if tag != "" {
		src = a.sameTag(tag) // no download when another app already has it
		f, ok := findModel(tag)
		if !ok {
			f, ok = a.cfg.Reused[tag]
		}
		if !ok {
			a.cancel = nil
			return errors.New("that model is not in the list")
		}
		m = &f
	}
	if src != nil {
		s := src.model()
		m = &s
	}
	if m == nil || (auto && a.pickErr != "") {
		a.cancel = nil
		return errors.New(a.pickErr)
	}
	if tag != "" && src == nil && a.cfg.Model != tag && !fitsDisk(*m, a.hw) {
		a.cancel = nil
		return errors.New("There is not enough free disk space for that model.")
	}
	a.setup = Setup{Phase: "engine", Model: m, Switch: !auto && a.cfg.Model != ""}
	a.busy.Add(1)
	go func() {
		defer a.busy.Add(-1)
		err := a.runSetup(ctx, *m, src, auto)
		cancel()
		a.mu.Lock()
		defer a.mu.Unlock()
		a.cancel = nil
		if err == nil {
			a.setup = Setup{Phase: "ready", Note: a.setup.Note}
			return
		}
		log.Print("setup: ", err)
		msg := "Setup stopped: " + err.Error() + "."
		if errors.Is(err, context.Canceled) {
			msg = "Setup is paused. Nothing you downloaded is lost."
		}
		if a.setup.Switch {
			a.setup = Setup{Phase: "ready", Note: "Your previous model is still in use. " + msg}
		} else {
			a.setup.Phase, a.setup.Error = "error", msg
		}
	}()
	return nil
}

func (a *App) looking() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.found == nil
}

// sameTag finds a listed model that another app has already downloaded. Call with mu held.
func (a *App) sameTag(tag string) *FoundModel {
	if a.found != nil {
		for i, f := range a.found.Models {
			if f.tag == tag && f.Why == "" {
				return &a.found.Models[i]
			}
		}
	}
	return nil
}

const tooSlow = 5 // tokens per second, below comfortable reading speed

func (a *App) runSetup(ctx context.Context, m Model, src *FoundModel, auto bool) error {
	if err := a.engine.install(ctx, a.meter()); err != nil {
		return err
	}
	err := a.engine.ensure(ctx)
	if err != nil && ctx.Err() == nil && exists(a.engine.sharedFile()) {
		// The Ollama that was already here won't run for us, so get our own.
		log.Print("shared engine: ", err)
		os.Rename(a.engine.sharedFile(), a.engine.sharedFile()+".failed")
		if err = a.engine.install(ctx, a.meter()); err == nil {
			err = a.engine.ensure(ctx)
		}
	}
	if err != nil {
		return err
	}
	for {
		a.set(func(s *Setup) { s.Phase, s.Model, s.Reused, s.Done, s.Total = "model", &m, src != nil, 0, 0 })
		var err error
		if !a.engine.hasModel(ctx, m.Tag) {
			if src != nil {
				err = a.engine.adopt(ctx, *src, a.meter())
				if err == nil && !a.engine.hasModel(ctx, m.Tag) {
					err = errors.New("the model from " + src.From + " could not be read")
				}
			} else {
				err = a.engine.pull(ctx, m.Tag, a.meter())
			}
		}
		var speed float64
		if err == nil {
			a.set(func(s *Setup) { s.Phase, s.Done, s.Total = "test", 0, 0 })
			speed, err = a.engine.benchmark(ctx, m)
			log.Printf("tested %s: %.1f tokens/s, %v", m.Tag, speed, err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		next, hasNext := smaller(m.Tag)
		if src != nil { // a reused model that disappoints gives way to the best download
			a.mu.Lock()
			if hasNext = a.pick != nil; hasNext {
				next = *a.pick
			}
			a.mu.Unlock()
			if next.Tag == m.Tag {
				next, hasNext = smaller(m.Tag)
			}
		}
		var missing notFoundError
		tryNext := auto && hasNext && (err != nil && (errors.As(err, &missing) || a.setupPhase() == "test" || src != nil) || err == nil && speed > 0 && speed < tooSlow)
		if tryNext {
			why := "was too slow on this computer"
			if err != nil {
				why = "did not run on this computer"
			}
			a.set(func(s *Setup) { s.Note = m.Name + " " + why + ", so you got " + next.Name + " instead." })
			a.engine.deleteModel(ctx, m.Tag)
			m, src = next, nil
			continue
		}
		if err != nil {
			return err
		}
		a.mu.Lock()
		a.cfg.Model, a.cfg.Speed = m.Tag, speed
		if src != nil {
			reused := map[string]Model{m.Tag: m}
			for k, v := range a.cfg.Reused {
				reused[k] = v
			}
			reused[m.Tag] = m
			a.cfg.Reused = reused
		}
		err = writeJSON(filepath.Join(a.dir, "config.json"), a.cfg)
		a.mu.Unlock()
		return err
	}
}

func (a *App) setupPhase() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.setup.Phase
}

// meter reports progress with a smoothed speed.
func (a *App) meter() func(done, total int64) {
	var last time.Time
	var lastDone int64
	var rate float64
	return func(done, total int64) {
		now := time.Now()
		if last.IsZero() || done < lastDone {
			last, lastDone = now, done
		}
		if dt := now.Sub(last).Seconds(); dt >= 1 {
			r := float64(done-lastDone) / dt
			if rate == 0 {
				rate = r
			}
			rate = rate*0.7 + r*0.3
			last, lastDone = now, done
		}
		a.set(func(s *Setup) { s.Done, s.Total, s.Rate = done, total, rate })
	}
}

func (a *App) close() { a.quitOnce.Do(func() { close(a.quit) }) }

const idleMinutes = 10

// watchIdle closes the app once its window has been gone for a while. It counts
// checks, not clock time, so waking from sleep doesn't look like a long absence.
func (a *App) watchIdle() {
	for range time.Tick(time.Minute) {
		a.mu.Lock()
		a.lastSeen++
		idle := a.lastSeen > idleMinutes
		a.mu.Unlock()
		if idle && a.busy.Load() == 0 && !a.store.hasReminders() {
			a.close()
			return
		}
	}
}

func (a *App) watchReminders() {
	for range time.Tick(5 * time.Second) {
		for _, r := range a.store.dueReminders(time.Now()) {
			go notify(r.Text)
		}
	}
}

// halt pauses a running setup and waits for it to let go.
func (a *App) halt() error {
	for i := 0; i < 150; i++ {
		a.mu.Lock()
		cancel := a.cancel
		a.mu.Unlock()
		if cancel == nil {
			return nil
		}
		cancel()
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("setup is still finishing a step. Try again in a moment")
}

// startOver goes back to the first screen. Downloads, chats and notes stay
// unless everything is true.
func (a *App) startOver(everything bool) error {
	log.Printf("starting over, everything: %v", everything)
	if a.wake != nil {
		a.wake()
	}
	if err := a.halt(); err != nil {
		return err
	}
	var err error
	if everything {
		err = errors.Join(a.removeDownloads(), a.store.clear())
	} else {
		a.mu.Lock()
		a.cfg.Model, a.cfg.Speed = "", 0
		a.setup = Setup{Phase: "new"}
		err = writeJSON(filepath.Join(a.dir, "config.json"), a.cfg)
		a.mu.Unlock()
	}
	if err != nil {
		log.Print("starting over: ", err)
	}
	a.mu.Lock()
	a.found = nil
	a.round++
	a.mu.Unlock()
	a.scan()
	go a.look(context.Background()) // the first screen shows that it is looking
	return err
}

// used reports if someone's chats, notes or downloads are here.
func (a *App) used() bool {
	l := a.store.life()
	chats, _ := filepath.Glob(filepath.Join(a.dir, "chats", "*.json"))
	return len(chats)+len(l.Notes)+len(l.Todos)+len(l.Reminders)+len(l.Memory) > 0 || exists(filepath.Join(a.dir, "models", "blobs"))
}

// downloaded reports if this app already has a model in its own folder.
func (a *App) downloaded(m *Model) bool {
	if m == nil {
		return false
	}
	name, tag, _ := strings.Cut(m.Tag, ":")
	return exists(filepath.Join(a.dir, "models", "manifests-v2", "ollama.com", "library", name, tag)) ||
		exists(filepath.Join(a.dir, "models", "manifests", "registry.ollama.ai", "library", name, tag))
}

// removeDownloads deletes the engine and models. Chats and notes stay.
func (a *App) removeDownloads() error {
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		return errors.New("wait for setup to finish first")
	}
	a.mu.Unlock()
	a.engine.stop()
	var err error
	for _, d := range []string{"engine", "engine.new", "models", "downloads", "config.json", "shared-engine.json", "shared-engine.json.failed", "engine-log.txt"} {
		e := os.RemoveAll(filepath.Join(a.dir, d))
		for i := 0; i < 10 && e != nil; i++ { // the engine may still be letting go of a file
			time.Sleep(200 * time.Millisecond)
			e = os.RemoveAll(filepath.Join(a.dir, d))
		}
		err = errors.Join(err, e)
	}
	a.mu.Lock()
	a.cfg, a.setup = Config{}, Setup{Phase: "new"}
	a.mu.Unlock()
	a.scan()
	return err
}

func outputDir() string {
	if d := os.Getenv("LOCALAI_DOCS"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Documents", appName)
}

func userFolders() []string {
	if d := os.Getenv("LOCALAI_DOCS"); d != "" {
		return []string{d}
	}
	home, _ := os.UserHomeDir()
	out := []string{}
	for _, n := range []string{"Documents", "Desktop", "Downloads"} {
		out = append(out, filepath.Join(home, n))
		if runtime.GOOS == "windows" {
			out = append(out, filepath.Join(home, "OneDrive", n))
		}
	}
	return out
}
