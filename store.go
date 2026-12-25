package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type Attachment struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type ToolUse struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Result string `json:"result"`
	OK     bool   `json:"ok"`
}

type Message struct {
	Role    string       `json:"role"`
	Content string       `json:"content"`
	Files   []Attachment `json:"files,omitempty"`
	Images  []string     `json:"images,omitempty"` // base64
	Tools   []ToolUse    `json:"tools,omitempty"`
}

type Chat struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Updated  time.Time       `json:"updated"`
	Messages []Message       `json:"messages"`
	Allowed  map[string]bool `json:"allowed,omitempty"` // permissions given for this chat
	Private  bool            `json:"private,omitempty"` // has seen the person's files or notes
}

type Note struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	Time time.Time `json:"time"`
}

type Todo struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Done bool   `json:"done"`
}

type Reminder struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
	Sent bool      `json:"sent"`
}

type Life struct {
	Notes     []Note     `json:"notes"`
	Todos     []Todo     `json:"todos"`
	Reminders []Reminder `json:"reminders"`
	Memory    []Note     `json:"memory"`
}

type Store struct {
	dir string
	mu  sync.Mutex
	l   Life
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func openStore(dir string) *Store {
	s := &Store{dir: dir}
	os.MkdirAll(filepath.Join(dir, "chats"), 0o700)
	p := filepath.Join(dir, "life.json")
	if err := readJSON(p, &s.l); err != nil && !os.IsNotExist(err) {
		os.Rename(p, p+".damaged") // never overwrite notes we couldn't read
	}
	return s
}

// edit changes notes, to-dos, reminders or memory and saves them.
func (s *Store) edit(f func(*Life)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.l)
	return writeJSON(filepath.Join(s.dir, "life.json"), s.l)
}

// clear erases every chat, note, to-do, reminder and remembered fact.
func (s *Store) clear() error {
	files, _ := filepath.Glob(filepath.Join(s.dir, "chats", "*.json*"))
	if d := filepath.Join(s.dir, "life.json.damaged"); exists(d) {
		files = append(files, d)
	}
	var err error
	for _, f := range files {
		err = errors.Join(err, os.Remove(f))
	}
	return errors.Join(err, s.edit(func(l *Life) { *l = Life{} }))
}

func (s *Store) life() Life {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Life{append([]Note{}, s.l.Notes...), append([]Todo{}, s.l.Todos...), append([]Reminder{}, s.l.Reminders...), append([]Note{}, s.l.Memory...)}
}

func (s *Store) hasReminders() bool {
	for _, r := range s.life().Reminders {
		if !r.Sent {
			return true
		}
	}
	return false
}

func (s *Store) dueReminders(now time.Time) (due []Reminder) {
	any := false
	for _, r := range s.life().Reminders {
		any = any || !r.Sent && !r.At.After(now)
	}
	if any {
		s.edit(func(l *Life) {
			for i, r := range l.Reminders {
				if !r.Sent && !r.At.After(now) {
					l.Reminders[i].Sent = true
					due = append(due, r)
				}
			}
		})
	}
	return
}

var idPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

func (s *Store) chatPath(id string) (string, error) {
	if !idPattern.MatchString(id) {
		return "", errors.New("unknown chat")
	}
	return filepath.Join(s.dir, "chats", id+".json"), nil
}

func (s *Store) chat(id string) (*Chat, error) {
	p, err := s.chatPath(id)
	if err != nil {
		return nil, err
	}
	c := &Chat{}
	return c, readJSON(p, c)
}

func (s *Store) saveChat(c *Chat) error {
	p, err := s.chatPath(c.ID)
	if err != nil {
		return err
	}
	c.Updated = time.Now()
	return writeJSON(p, c)
}

func (s *Store) deleteChat(id string) error {
	p, err := s.chatPath(id)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

type chatSummary struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Updated time.Time `json:"updated"`
}

func (s *Store) chats() []chatSummary {
	out := []chatSummary{}
	files, _ := filepath.Glob(filepath.Join(s.dir, "chats", "*.json"))
	for _, f := range files {
		var c chatSummary
		if readJSON(f, &c) == nil {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out
}

func titleFrom(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	if r := []rune(t); len(r) > 48 {
		t = strings.TrimSpace(string(r[:48])) + "…"
	}
	if t == "" {
		t = "New chat"
	}
	return t
}
