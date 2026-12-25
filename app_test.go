package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCalculate(t *testing.T) {
	for in, want := range map[string]float64{
		"2+3*4": 14, "(48.50 + 12) * 1.2": 72.6, "15% of 80": 12, "80 + 15%": 92, "200 - 10%": 180, "2^10": 1024, "2^-1": .5,
		"-2^2": -4, "10 % 3": 1, "sqrt(16) + abs(-3)": 7, "1,234.5 × 2": 2469, "184.50*(1+15%)/5": 42.435, "50%": .5, "$20 ÷ 4": 5,
	} {
		if got, err := calculate(in); err != nil || math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "1/0", "2+", "(1", "hello", "1 2", strings.Repeat("(", 5000), "import(1)"} {
		if v, err := calculate(in); err == nil {
			t.Errorf("%q gave %v, want an error", in, v)
		}
	}
}

func TestConvert(t *testing.T) {
	for _, c := range []struct {
		v        float64
		from, to string
		want     float64
	}{{350, "°F", "Celsius", 176.6667}, {-40, "c", "f", -40}, {2, "cups", "ml", 473.1765}, {10, "miles", "km", 16.0934}, {5, "feet", "cm", 152.4}, {150, "pounds", "kg", 68.0389}, {6, "inches", "cm", 15.24}, {100, "km/h", "mph", 62.1371}, {1, "litre", "cups", 4.2268}} {
		if got, err := convert(c.v, c.from, c.to); err != nil || math.Abs(got-c.want) > 1e-3 {
			t.Errorf("%v %s to %s = %v, %v", c.v, c.from, c.to, got, err)
		}
	}
	if _, err := convert(1, "kg", "km"); err == nil {
		t.Error("kg to km should fail")
	}
}

func TestPickModel(t *testing.T) {
	mac := func(ram float64) Hardware { return Hardware{AppleSilicon: true, RAMGB: ram, DiskFreeGB: 500} }
	for _, c := range []struct {
		name string
		h    Hardware
		want string
	}{
		{"8 GB Mac", mac(8), "qwen3.5:4b"},
		{"16 GB Mac", mac(16), "qwen3.5:9b"},
		{"24 GB Mac", mac(24), "gemma4:12b"},
		{"32 GB Mac", mac(32), "gemma4:26b-a4b-it-qat"},
		{"48 GB Mac", mac(48), "qwen3.6:35b"},
		{"64 GB Mac", mac(64), "qwen4:35b-a3b"},
		{"16 GB Mac with little disk", Hardware{AppleSilicon: true, RAMGB: 16, DiskFreeGB: 14.5}, "qwen3.5:4b"},
		{"16 GB Intel Mac", Hardware{RAMGB: 16, DiskFreeGB: 500}, "qwen3.5:4b"},
		{"4 GB laptop", Hardware{RAMGB: 4, DiskFreeGB: 500}, "qwen3.5:0.8b"},
		{"12 GB graphics card", Hardware{RAMGB: 32, VRAMGB: 12, DiskFreeGB: 500}, "qwen3.5:9b"},
		{"24 GB graphics card", Hardware{RAMGB: 64, VRAMGB: 24, DiskFreeGB: 500}, "gemma4:26b-a4b-it-qat"},
	} {
		if m, err := pickModel(c.h); err != nil || m.Tag != c.want {
			t.Errorf("%s: got %s, %v; want %s", c.name, m.Tag, err, c.want)
		}
	}
	if _, err := pickModel(Hardware{AppleSilicon: true, RAMGB: 16, DiskFreeGB: 6}); err == nil {
		t.Error("a full disk should be reported")
	}
	if n, v := parseNvidia("NVIDIA GeForce GTX 1050, 2048\nNVIDIA GeForce RTX 4070, 12282\n"); n != "NVIDIA GeForce RTX 4070" || math.Round(v) != 12 {
		t.Errorf("nvidia: %s %v", n, v)
	}
}

func zipOf(files map[string]string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for n, c := range files {
		w, _ := z.Create(n)
		io.WriteString(w, c)
	}
	z.Close()
	return b.Bytes()
}

func TestDocuments(t *testing.T) {
	docx := zipOf(map[string]string{"word/document.xml": `<w:document xmlns:w="x"><w:p><w:r><w:t>Rent is </w:t></w:r><w:r><w:t>£900</w:t></w:r></w:p><w:p><w:t>Due Friday</w:t></w:p></w:document>`})
	xlsx := zipOf(map[string]string{"xl/sharedStrings.xml": `<sst><si><t>Item</t></si><si><r><t>Mi</t></r><r><t>lk</t></r></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>0</v></c><c t="s"><v>1</v></c><c><v>2.5</v></c></row></sheetData></worksheet>`})
	for _, c := range []struct {
		name, want string
		b          []byte
	}{{"a.docx", "Rent is £900\nDue Friday", docx}, {"a.xlsx", "Item | Milk | 2.5", xlsx}, {"a.md", "héllo", []byte("héllo")}, {"a.html", "Hi there", []byte("<script>bad()</script><p>Hi <b>there</b>")}} {
		if got, err := documentText(c.name, c.b); err != nil || !strings.Contains(got, c.want) || strings.Contains(got, "bad()") {
			t.Errorf("%s: %q, %v", c.name, got, err)
		}
	}
	for n, b := range map[string][]byte{"a.pdf": []byte("%PDF-1.4 broken"), "b.docx": []byte("no"), "c.bin": {0, 1, 2}, "d.txt": nil} {
		if _, err := documentText(n, b); err == nil {
			t.Errorf("%s should give an error", n)
		}
	}
	long := strings.Repeat("Ordinary filler sentence about nothing. ", 2000) + "The wifi password is tangerine. " + strings.Repeat("More filler here. ", 2000)
	if got, cut := relevantParts(long, "what is the wifi password?", 6000); !cut || len(got) > 6000 || !strings.Contains(got, "tangerine") {
		t.Errorf("the matching part was not kept (%d bytes)", len(got))
	}
}

func tgz(entries ...*tar.Header) []byte {
	var b bytes.Buffer
	g := gzip.NewWriter(&b)
	w := tar.NewWriter(g)
	for _, h := range entries {
		body := []byte("#!/bin/sh\n")
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		w.WriteHeader(h)
		if h.Typeflag == tar.TypeReg {
			w.Write(body)
		}
	}
	w.Close()
	g.Close()
	return b.Bytes()
}

// The Mac engine arrives as a flat .tgz holding symlinks.
func TestExtract(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "ollama-darwin.tgz")
	os.WriteFile(good, tgz(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}, &tar.Header{Name: "ollama", Typeflag: tar.TypeReg, Mode: 0o755},
		&tar.Header{Name: "libx.1.dylib", Typeflag: tar.TypeReg, Mode: 0o644}, &tar.Header{Name: "libx.dylib", Typeflag: tar.TypeSymlink, Linkname: "libx.1.dylib"}), 0o600)
	e := &Engine{dir: dir}
	if err := extract(good, e.root()); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(e.binary())
	if err != nil || st.Mode()&0o100 == 0 {
		t.Fatalf("engine is not runnable: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.root(), "libx.dylib")); err != nil {
		t.Error(err)
	}
	for _, h := range []*tar.Header{{Name: "../evil", Typeflag: tar.TypeReg}, {Name: "l", Typeflag: tar.TypeSymlink, Linkname: "../../etc"}, {Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}} {
		bad := filepath.Join(dir, "bad.tgz")
		os.WriteFile(bad, tgz(h), 0o600)
		if err := extract(bad, filepath.Join(dir, "out")); err == nil {
			t.Errorf("%s -> %s should be refused", h.Name, h.Linkname)
		}
	}
}

func TestDownload(t *testing.T) {
	retryWait = func(int) time.Duration { return 0 }
	data := bytes.Repeat([]byte("engine"), 100000)
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls == 1 {
			w.Header().Set("Content-Length", "600000")
			w.Write(data[:250000])
			return // dropped connection
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}))
	defer s.Close()
	dest := filepath.Join(t.TempDir(), "d", "f")
	if err := download(context.Background(), s.URL, dest, sha, func(int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, data) || calls != 2 {
		t.Errorf("resume failed after %d calls", calls)
	}
	if err := download(context.Background(), s.URL, dest+"2", strings.Repeat("0", 64), func(int64, int64) {}); err == nil {
		t.Error("a damaged download must be refused")
	}
}

// fakeEngine plays back scripted model turns and records what it was sent.
type fakeEngine struct {
	turns []string
	seen  []chatRequest
	speed map[string]int // tokens per second by model
	gone  map[string]bool
}

func (f *fakeEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/chat":
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		f.seen = append(f.seen, req)
		if f.speed != nil {
			json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": "The sea."}, "done": true, "eval_count": f.speed[req.Model], "eval_duration": 1e9})
			return
		}
		io.WriteString(w, f.turns[0]+"\n"+`{"done":true}`+"\n")
		if len(f.turns) > 1 {
			f.turns = f.turns[1:]
		}
	case "/api/show":
		w.WriteHeader(404)
	case "/api/pull":
		var in struct{ Model string }
		json.NewDecoder(r.Body).Decode(&in)
		if f.gone[in.Model] {
			io.WriteString(w, `{"error":"pull model manifest: file does not exist"}`)
			return
		}
		io.WriteString(w, `{"status":"downloading","digest":"a","total":10,"completed":5}`+"\n"+`{"status":"success"}`+"\n")
	}
}

func call(name, args string) string {
	return `{"message":{"role":"assistant","tool_calls":[{"function":{"name":"` + name + `","arguments":` + args + `}}]}}`
}

func testApp(t *testing.T, f *fakeEngine) *App {
	t.Setenv("LOCALAI_DOCS", t.TempDir())
	t.Setenv("LOCALAI_ENGINE", "/unused")
	s := httptest.NewServer(f)
	t.Cleanup(s.Close)
	a := newApp(t.TempDir(), running{Port: 1, Token: "secret"})
	a.engine.base = s.URL
	a.cfg.Model = "qwen3.5:4b"
	return a
}

func TestAgentUsesTools(t *testing.T) {
	f := &fakeEngine{turns: []string{call("calculator", `{"expression":"15% of 80"}`), call("todo_list", `{"action":"add","item":"Buy milk"}`), call("set_reminder", `{"text":"Call Sam","in_minutes":"30"}`), `{"message":{"content":"It is 12."}}`}}
	a := testApp(t, f)
	c := &Chat{ID: newID(), Messages: []Message{{Role: "user", Content: "tip?"}}}
	m, err := a.answer(context.Background(), c, false, func(event) {})
	if err != nil || m.Content != "It is 12." || len(m.Tools) != 3 || !m.Tools[0].OK || !m.Tools[2].OK {
		t.Fatalf("%+v %v", m, err)
	}
	last := f.seen[3].Messages
	if !strings.Contains(last[3].Content, "= 12") || last[3].Role != "tool" {
		t.Errorf("the model did not get the result: %+v", last[3])
	}
	l := openStore(a.dir).life() // also proves it was saved
	if len(l.Todos) != 1 || len(l.Reminders) != 1 || len(a.store.dueReminders(time.Now().Add(29*time.Minute))) != 0 || len(a.store.dueReminders(time.Now().Add(31*time.Minute))) != 1 {
		t.Errorf("%+v", l)
	}
}

func TestAgentStopsLooping(t *testing.T) {
	a := testApp(t, &fakeEngine{turns: []string{`{"message":{"content":"Hm. ","tool_calls":[{"function":{"name":"nope","arguments":{}}}]}}`}})
	if _, err := a.answer(context.Background(), &Chat{Messages: []Message{{Role: "user", Content: "x"}}}, false, func(event) {}); err != nil {
		t.Fatal(err)
	}
}

func TestAgentStopsRepeating(t *testing.T) {
	a := testApp(t, &fakeEngine{turns: []string{`{"message":{"content":"Sure. ` + strings.Repeat("capable, ", 60) + `"}}`}})
	notice := ""
	_, err := a.answer(context.Background(), &Chat{Messages: []Message{{Role: "user", Content: "x"}}}, false, func(e event) {
		if e["type"] == "notice" {
			notice = e["text"].(string)
		}
	})
	if err != nil || !strings.Contains(notice, "repeating") {
		t.Errorf("%q, %v", notice, err)
	}
	if repeating(strings.Repeat("| Milk | 2.50 |\n| Bread | 3.10 |\n| Eggs, free range, large, a dozen | 4.20 |\n| Cheese 1 |\n", 1) + strings.Repeat("x y z ", 5)) {
		t.Error("a normal table was stopped")
	}
}

// Files need permission, and once a chat has seen them going online does too.
func TestPermissions(t *testing.T) {
	f := &fakeEngine{}
	a := testApp(t, f)
	secret := filepath.Join(userFolders()[0], "tax 2026.txt")
	os.WriteFile(secret, []byte("Refund: 412"), 0o600)
	p, _ := json.Marshal(secret)
	script := func() []string {
		return []string{call("find_files", `{"name":"tax"}`), call("read_file", `{"path":`+string(p)+`}`), call("web_search", `{"query":"refund 412"}`), `{"message":{"content":"ok"}}`}
	}
	run := func(answers ...string) (Message, []string) {
		f.turns = script()
		var asked []string
		m, err := a.answer(context.Background(), &Chat{Messages: []Message{{Role: "user", Content: "x"}}}, false, func(e event) {
			if e["type"] == "ask" {
				asked = append(asked, e["question"].(string))
				a.mu.Lock()
				a.confirms[e["id"].(string)] <- answers[0]
				a.mu.Unlock()
				answers = answers[1:]
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		return m, asked
	}
	m, asked := run("chat", "no")
	if len(asked) != 2 || !strings.Contains(asked[1], "internet") || !strings.Contains(m.Tools[1].Result, "412") || m.Tools[2].OK {
		t.Errorf("asked %q, tools %+v", asked, m.Tools)
	}
	m, _ = run("no", "no")
	for _, u := range m.Tools[:2] {
		if u.OK || strings.Contains(u.Result, "412") {
			t.Errorf("refused, but got %+v", u)
		}
	}
	for _, path := range []string{"/etc/passwd", filepath.Join(userFolders()[0], "..", "x")} {
		if _, err := readFile(context.Background(), a, args{"path": path}); err == nil {
			t.Errorf("%s should be out of reach", path)
		}
	}
	os.Symlink("/etc/hostname", filepath.Join(userFolders()[0], "link.txt"))
	if _, err := readFile(context.Background(), a, args{"path": filepath.Join(userFolders()[0], "link.txt")}); err == nil {
		t.Error("a link must not lead outside")
	}
}

func TestSaveDocument(t *testing.T) {
	a := testApp(t, &fakeEngine{})
	for _, c := range [][2]string{{"letter.txt", "letter.txt"}, {"letter.txt", "letter 2.txt"}, {"../../run.sh", "run.sh.txt"}} {
		out, err := saveDocument(context.Background(), a, args{"filename": c[0], "content": "hi"})
		if err != nil || !strings.HasSuffix(out, c[1]) || !strings.Contains(out, outputDir()) {
			t.Errorf("%s: %s, %v", c[0], out, err)
		}
	}
}

func TestSetupStepsDown(t *testing.T) {
	f := &fakeEngine{speed: map[string]int{"gemma4:12b": 2, "qwen3.5:4b": 30}, gone: map[string]bool{"qwen3.5:9b": true}}
	a := testApp(t, f)
	m, _ := findModel("gemma4:12b") // too slow, and the next one down is unavailable
	if err := a.runSetup(context.Background(), m, nil, true); err != nil || a.cfg.Model != "qwen3.5:4b" {
		t.Fatalf("got %s, %v", a.cfg.Model, err)
	}
	var missing notFoundError
	m, _ = findModel("qwen3.5:9b")
	if err := a.runSetup(context.Background(), m, nil, false); !errors.As(err, &missing) || a.cfg.Model != "qwen3.5:4b" {
		t.Errorf("a chosen model must not be swapped quietly: %s, %v", a.cfg.Model, err)
	}
}

func TestStartOver(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := testApp(t, &fakeEngine{})
	c := &Chat{ID: newID(), Title: "x"}
	a.store.saveChat(c)
	a.store.edit(func(l *Life) { l.Notes = []Note{{ID: "1", Text: "keep"}} })
	put(t, filepath.Join(a.dir, "models", "manifests-v2", "ollama.com", "library", "qwen3.5", "4b"), []byte("{}"))
	if err := a.startOver(false); err != nil {
		t.Fatal(err)
	}
	m, _ := findModel("qwen3.5:4b")
	if a.cfg.Model != "" || !a.used() || a.setup.Phase != "new" || len(a.store.chats()) != 1 || len(a.store.life().Notes) != 1 || !a.downloaded(&m) {
		t.Errorf("starting over lost something: %+v %+v", a.cfg, a.store.life())
	}
	if err := a.startOver(true); err != nil {
		t.Fatal(err)
	}
	if a.used() || a.round != 2 || len(a.store.chats()) != 0 || len(a.store.life().Notes) != 0 || a.downloaded(&m) || a.setup.Phase != "new" {
		t.Error("erase everything left something behind")
	}
}

func TestOnlyOwnWindowGetsIn(t *testing.T) {
	a := testApp(t, &fakeEngine{})
	for _, c := range []struct {
		host, origin, cookie string
		want                 int
	}{{"127.0.0.1:1", "", "secret", 200}, {"127.0.0.1:1", "", "wrong", 401}, {"127.0.0.1:1", "", "", 401}, {"evil.com", "", "secret", 403}, {"127.0.0.1:1", "http://evil.com", "secret", 403}} {
		r := httptest.NewRequest("GET", "/api/state", nil)
		r.Host = c.host
		r.Header.Set("Origin", c.origin)
		r.AddCookie(&http.Cookie{Name: cookieName, Value: c.cookie})
		w := httptest.NewRecorder()
		a.routes().ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%+v: got %d", c, w.Code)
		}
	}
	for ip, want := range map[string]bool{"8.8.8.8": true, "127.0.0.1": false, "192.168.1.1": false, "169.254.169.254": false, "::1": false, "100.64.0.1": false, "::ffff:10.0.0.1": false} {
		if publicIP(net.ParseIP(ip)) != want {
			t.Errorf("%s: public should be %v", ip, want)
		}
	}
}

func TestSearchResults(t *testing.T) {
	h := parseDuck([]byte(`<div><a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fa&rut=1">An <b>example</b></a><a class="result__snippet">Some  text</a></div>`))
	if len(h) != 1 || h[0] != (hit{"An example", "https://example.com/a", "Some text"}) {
		t.Errorf("%+v", h)
	}
}
