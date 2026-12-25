package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFiles embed.FS

const cookieName = "mylocalai"

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFiles, "web")
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "mylocalai") })
	mux.HandleFunc("GET /api/state", a.getState)
	mux.HandleFunc("POST /api/setup", a.postSetup)
	mux.HandleFunc("POST /api/look", func(w http.ResponseWriter, _ *http.Request) {
		a.scan() // hardware and free space first, since they decide what fits
		a.look(context.Background())
		reply(w, nil, nil)
	})
	mux.HandleFunc("POST /api/setup/pause", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		if a.cancel != nil {
			a.cancel()
		}
		a.mu.Unlock()
		reply(w, nil, nil)
	})
	mux.HandleFunc("GET /api/chats", func(w http.ResponseWriter, _ *http.Request) { reply(w, a.store.chats(), nil) })
	mux.HandleFunc("GET /api/chats/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, err := a.store.chat(r.PathValue("id"))
		reply(w, c, err)
	})
	mux.HandleFunc("DELETE /api/chats/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, nil, a.store.deleteChat(r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/chat", a.postChat)
	mux.HandleFunc("POST /api/confirm", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ ID, Answer string }
		if !read(w, r, &in) {
			return
		}
		a.mu.Lock()
		ch := a.confirms[in.ID]
		a.mu.Unlock()
		if ch != nil {
			select {
			case ch <- in.Answer:
			default:
			}
		}
		reply(w, nil, nil)
	})
	mux.HandleFunc("POST /api/file", a.postFile)
	mux.HandleFunc("GET /api/life", func(w http.ResponseWriter, _ *http.Request) { reply(w, a.store.life(), nil) })
	mux.HandleFunc("POST /api/life", a.postLife)
	mux.HandleFunc("GET /api/models", a.getModels)
	mux.HandleFunc("DELETE /api/models", func(w http.ResponseWriter, r *http.Request) {
		tag := r.URL.Query().Get("tag")
		a.mu.Lock()
		current, setting := a.cfg.Model, a.cancel != nil
		a.mu.Unlock()
		if tag == current || setting {
			reply(w, nil, errors.New("that model is in use"))
			return
		}
		reply(w, nil, a.engine.deleteModel(r.Context(), tag))
	})
	mux.HandleFunc("POST /api/remove", func(w http.ResponseWriter, _ *http.Request) { reply(w, nil, a.removeDownloads()) })
	mux.HandleFunc("POST /api/restart", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Everything bool }
		if read(w, r, &in) {
			reply(w, nil, a.startOver(in.Everything))
		}
	})
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, nil, nil)
		time.AfterFunc(200*time.Millisecond, a.close)
	})
	return a.guard(mux)
}

// guard lets in only this app's own window. The key arrives once in the link
// the app opens; checking Host and Origin keeps other websites out.
func (a *App) guard(next http.Handler) http.Handler {
	self := fmt.Sprintf("127.0.0.1:%d", a.run.Port)
	valid := func(t string) bool { return subtle.ConstantTimeCompare([]byte(t), []byte(a.run.Token)) == 1 }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if o := r.Header.Get("Origin"); r.Host != self || o != "" && o != "http://"+self {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		if t := r.URL.Query().Get("t"); r.URL.Path == "/" && t != "" && valid(t) {
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			// A page, not a redirect: strict cookies are not sent on a redirect that began outside the browser.
			h.Set("Content-Type", "text/html")
			io.WriteString(w, `<!doctype html><meta http-equiv="refresh" content="0;url=/"><link rel="icon" href="data:,"><title>Desk Goblin</title>`)
			return
		}
		c, err := r.Cookie(cookieName)
		if err != nil || !valid(c.Value) {
			h.Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `<!doctype html><title>Desk Goblin</title><p style="font:18px system-ui;margin:20vh auto;max-width:30em">Please open Desk Goblin from its app icon.</p>`)
			return
		}
		if r.URL.Path != "/api/ping" {
			a.mu.Lock()
			a.lastSeen = 0
			a.mu.Unlock()
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		v = map[string]string{"error": err.Error()}
	} else if v == nil {
		v = map[string]bool{"ok": true}
	}
	json.NewEncoder(w).Encode(v)
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 80<<20)).Decode(v); err != nil {
		reply(w, nil, errors.New("the request could not be read"))
		return false
	}
	return true
}

func (a *App) getState(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var cur *Model
	if a.cfg.Model != "" {
		m := a.lookup(a.cfg.Model)
		cur = &m
	}
	reply(w, map[string]any{
		"version": version, "hardware": a.hw, "pick": a.pick, "found": a.found, "reuse": a.reuse, "downloaded": a.downloaded(a.pick), "problem": a.pickErr, "setup": a.setup,
		"model": cur, "speed": a.cfg.Speed, "configured": a.cfg.Model != "", "saveFolder": outputDir(), "round": a.round, "used": a.used(),
	}, nil)
}

func (a *App) postSetup(w http.ResponseWriter, r *http.Request) {
	var in struct{ Tag, ID string }
	if read(w, r, &in) {
		reply(w, nil, a.beginSetup(in.Tag, in.ID))
	}
}

func (a *App) getModels(w http.ResponseWriter, r *http.Request) {
	type row struct {
		Model
		Fits      bool   `json:"fits"`
		Installed bool   `json:"installed"`
		Current   bool   `json:"current"`
		Best      bool   `json:"best"`
		Here      string `json:"here,omitempty"` // the other app that already has it
		ID        string `json:"id,omitempty"`
		Why       string `json:"why,omitempty"`
	}
	have := map[string]bool{}
	list, err := a.engine.models(r.Context())
	if err != nil {
		log.Print("models: ", err)
	}
	for _, m := range list {
		have[m.Name] = true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rows := []row{}
	listed := map[string]bool{}
	for _, m := range ladder {
		r := row{Model: m, Fits: m.NeedGB <= budget(a.hw), Installed: have[m.Tag], Current: m.Tag == a.cfg.Model, Best: a.pick != nil && m.Tag == a.pick.Tag}
		if f := a.sameTag(m.Tag); f != nil {
			r.Here = f.From
		}
		listed[m.Tag] = true
		rows = append(rows, r)
	}
	if a.found != nil {
		for _, f := range a.found.Models {
			if f.tag != "" && listed[f.tag] && f.Why == "" {
				continue
			}
			listed[f.tag] = true
			rows = append(rows, row{Model: f.model(), Fits: f.Fits, Installed: have[f.tag], Current: f.tag != "" && f.tag == a.cfg.Model, Here: f.From, ID: f.ID, Why: f.Why})
		}
	}
	for tag, m := range a.cfg.Reused { // still works after the other app is gone
		if !listed[tag] && have[tag] {
			rows = append(rows, row{Model: m, Fits: true, Installed: true, Current: tag == a.cfg.Model, Here: "another app"})
		}
	}
	reply(w, rows, nil)
}

func (a *App) postFile(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFile))
	if err != nil {
		reply(w, nil, errors.New("that file is too big (the limit is 30 MB)"))
		return
	}
	name := filepath.Base(r.URL.Query().Get("name"))
	text, err := documentText(name, b)
	reply(w, Attachment{name, clip(text, 2<<20)}, err)
}

func (a *App) postLife(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind, Action, ID, Text string
		At                     time.Time
	}
	if !read(w, r, &in) {
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Action == "add" && in.Text == "" {
		reply(w, nil, errors.New("write something first"))
		return
	}
	dropNote := func(n []Note) []Note {
		out := []Note{}
		for _, x := range n {
			if x.ID != in.ID {
				out = append(out, x)
			}
		}
		return out
	}
	err := a.store.edit(func(l *Life) {
		switch in.Kind + " " + in.Action {
		case "note add":
			l.Notes = append(l.Notes, Note{newID(), in.Text, time.Now()})
		case "note remove":
			l.Notes = dropNote(l.Notes)
		case "memory add":
			l.Memory = append(l.Memory, Note{newID(), in.Text, time.Now()})
		case "memory remove":
			l.Memory = dropNote(l.Memory)
		case "todo add":
			l.Todos = append(l.Todos, Todo{ID: newID(), Text: in.Text})
		case "todo toggle":
			for i := range l.Todos {
				if l.Todos[i].ID == in.ID {
					l.Todos[i].Done = !l.Todos[i].Done
				}
			}
		case "todo remove":
			for i := range l.Todos {
				if l.Todos[i].ID == in.ID {
					l.Todos = append(l.Todos[:i], l.Todos[i+1:]...)
					break
				}
			}
		case "reminder add":
			l.Reminders = append(l.Reminders, Reminder{newID(), in.Text, in.At, false})
		case "reminder remove":
			for i := range l.Reminders {
				if l.Reminders[i].ID == in.ID {
					l.Reminders = append(l.Reminders[:i], l.Reminders[i+1:]...)
					break
				}
			}
		}
	})
	reply(w, a.store.life(), err)
}

func (a *App) postChat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID     string
		Text   string
		Title  string
		Files  []Attachment
		Images []string
		Think  bool
		Retry  bool
	}
	if !read(w, r, &in) {
		return
	}
	if a.setupPhase() == "new" || a.setupPhase() == "error" {
		reply(w, nil, errors.New("finish setup first"))
		return
	}
	c := &Chat{ID: newID(), Title: titleFrom(in.Title)}
	if in.ID != "" {
		var err error
		if c, err = a.store.chat(in.ID); err != nil {
			reply(w, nil, errors.New("that chat no longer exists"))
			return
		}
	}
	for i, img := range in.Images {
		b, err := base64.StdEncoding.DecodeString(img)
		if err != nil || !strings.HasPrefix(http.DetectContentType(b), "image/") {
			reply(w, nil, fmt.Errorf("picture %d could not be read", i+1))
			return
		}
	}
	if in.Retry {
		for n := len(c.Messages); n > 0 && c.Messages[n-1].Role == "assistant"; n-- {
			c.Messages = c.Messages[:n-1]
		}
	} else {
		if len(in.Files) > 0 {
			c.Private = true
			if c.Title == "New chat" {
				c.Title = titleFrom(in.Files[0].Name)
			}
		}
		if len(in.Images) > 0 {
			c.Private = true
		}
		c.Messages = append(c.Messages, Message{Role: "user", Content: in.Text, Files: in.Files, Images: in.Images})
	}
	if len(c.Messages) == 0 {
		reply(w, nil, errors.New("write something first"))
		return
	}
	if err := a.store.saveChat(c); err != nil {
		reply(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	rc := http.NewResponseController(w)
	var mu sync.Mutex
	emit := func(e event) {
		mu.Lock()
		defer mu.Unlock()
		var b bytes.Buffer
		json.NewEncoder(&b).Encode(e)
		w.Write(b.Bytes())
		rc.Flush()
	}
	emit(event{"type": "chat", "id": c.ID, "title": c.Title})
	msg, err := a.answer(r.Context(), c, in.Think, emit)
	stopped := errors.Is(err, context.Canceled) || r.Context().Err() != nil
	if strings.TrimSpace(msg.Content) != "" || len(msg.Tools) > 0 {
		msg.Content = strings.TrimSpace(msg.Content)
		c.Messages = append(c.Messages, msg)
	}
	if _, gone := a.store.chat(c.ID); gone == nil { // don't bring back a chat deleted meanwhile
		if serr := a.store.saveChat(c); serr != nil {
			log.Print("saving chat: ", serr)
		}
	}
	if err != nil && !stopped {
		log.Print("chat: ", err)
		emit(event{"type": "error", "text": "Something went wrong: " + err.Error() + "."})
		return
	}
	emit(event{"type": "done"})
}
