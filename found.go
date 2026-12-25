package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// This file looks for AI programs and models that are already on the computer
// and reuses a model without downloading or duplicating it. The scan only
// reads the folders those programs are known to use. It changes nothing in
// them and sends nothing anywhere.

type Harness struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Running bool   `json:"running"`
}

type FoundModel struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	From   string  `json:"from"`
	SizeGB float64 `json:"sizeGB"`
	Fits   bool    `json:"fits"`
	Why    string  `json:"why,omitempty"` // set when this app can't use it
	Good   bool    `json:"good"`          // a recent general model, fine to pick by itself

	tag      string // the engine's name for it
	root     string // an Ollama store, or empty
	manifest string // path inside root
	file     string // a single model file
	vision   string // the picture-reading half that goes with it
}

type Found struct {
	Harnesses []Harness    `json:"harnesses"`
	Models    []FoundModel `json:"models"`
}

type harnessSpec struct {
	name, kind string
	apps       []string // Mac app names, also tried as Windows program folders
	bins       []string
	dirs       []string // folders under the home folder that prove it is installed
	port       int
}

var harnessSpecs = []harnessSpec{
	{"Ollama", "Runs models", []string{"Ollama"}, []string{"ollama"}, nil, 11434},
	{"LM Studio", "Runs models", []string{"LM Studio"}, []string{"lms"}, nil, 1234},
	{"llama.cpp", "Runs models", nil, []string{"llama-server", "llama-cli"}, nil, 0},
	{"MLX", "Runs models", nil, []string{"mlx_lm.server", "mlx_lm.generate", "mlx_lm"}, nil, 0},
	{"vLLM", "Runs models", nil, []string{"vllm"}, nil, 0},
	{"KoboldCpp", "Runs models", nil, []string{"koboldcpp"}, nil, 0},
	{"LocalAI", "Runs models", []string{"LocalAI"}, []string{"local-ai"}, nil, 0},
	{"Jan", "Chat app", []string{"Jan"}, []string{"jan"}, nil, 1337},
	{"GPT4All", "Chat app", []string{"GPT4All", "gpt4all/bin/gpt4all"}, nil, []string{"gpt4all"}, 0},
	{"Msty", "Chat app", []string{"Msty", "MstyStudio", "Msty Studio"}, nil, nil, 0},
	{"AnythingLLM", "Chat app", []string{"AnythingLLM"}, nil, nil, 0},
	{"Open WebUI", "Chat app", []string{"Open WebUI"}, []string{"open-webui"}, nil, 0},
	{"Claude Code", "Coding agent", nil, []string{"claude"}, nil, 0},
	{"Codex", "Coding agent", []string{"Codex"}, []string{"codex"}, nil, 0},
	{"Gemini CLI", "Coding agent", nil, []string{"gemini"}, nil, 0},
	{"OpenCode", "Coding agent", []string{"OpenCode"}, []string{"opencode"}, nil, 0},
	{"Goose", "Coding agent", []string{"Goose"}, []string{"goose"}, nil, 0},
	{"Aider", "Coding agent", nil, []string{"aider"}, nil, 0},
	{"Cursor", "Coding agent", []string{"Cursor"}, []string{"cursor"}, nil, 0},
	{"Continue", "Coding agent", nil, []string{"cn"}, []string{".continue"}, 0},
}

func homePath(parts ...string) string {
	h, _ := os.UserHomeDir()
	return filepath.Join(append([]string{h}, parts...)...)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// findProgram also looks in the usual install folders, because an app opened
// from its icon doesn't get the terminal's PATH.
func findProgram(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", homePath(".local", "bin"), homePath("bin"), homePath(".cargo", "bin"), homePath("go", "bin"),
		homePath(".bun", "bin"), homePath(".npm-global", "bin"), homePath(".lmstudio", "bin"), homePath(".opencode", "bin"), homePath(".claude", "local")}
	nvm, _ := filepath.Glob(homePath(".nvm", "versions", "node", "*", "bin"))
	for _, d := range append(dirs, nvm...) {
		if st, err := os.Stat(filepath.Join(d, name)); err == nil && !st.IsDir() {
			return filepath.Join(d, name)
		}
	}
	return ""
}

func findApp(name string) string {
	var tries []string
	switch runtime.GOOS {
	case "darwin":
		tries = []string{filepath.Join("/Applications", name+".app"), homePath("Applications", name+".app")}
	case "windows":
		for _, env := range []string{"LOCALAPPDATA", "ProgramFiles"} {
			if d := os.Getenv(env); d != "" {
				tries = append(tries, filepath.Join(d, "Programs", name), filepath.Join(d, name))
			}
		}
	}
	for _, p := range tries {
		if exists(p) {
			return p
		}
	}
	return ""
}

func scanHarnesses() []Harness {
	out := []Harness{}
	quick := &http.Client{Timeout: 400 * time.Millisecond, Transport: &http.Transport{}}
	for _, s := range harnessSpecs {
		found := false
		for _, a := range s.apps {
			found = found || findApp(a) != ""
		}
		for _, b := range s.bins {
			found = found || findProgram(b) != ""
		}
		for _, d := range s.dirs {
			found = found || exists(homePath(d))
		}
		h := Harness{Name: s.name, Kind: s.kind}
		if found && s.port != 0 {
			if res, err := quick.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/models", s.port)); err == nil {
				res.Body.Close()
				h.Running = true
			}
		}
		if found {
			out = append(out, h)
		}
	}
	return out
}

func scanFound(ctx context.Context, h Hardware, own string) Found {
	f := Found{Harnesses: scanHarnesses(), Models: []FoundModel{}}
	seen := map[string]bool{}
	add := func(m FoundModel, key string) {
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		sum := sha256.Sum256([]byte(key))
		m.ID = hex.EncodeToString(sum[:8])
		m.Fits = needGB(m) <= budget(h)
		m.Good = m.Why == "" && goodModel(m)
		f.Models = append(f.Models, m)
	}
	for _, root := range ollamaStores(ctx) {
		if !sameFile(root, own) {
			scanOllama(root, add)
		}
	}
	var done []string
	for _, d := range modelFolders() {
		again := false // "models" and "Models" are one folder on most Macs
		for _, p := range done {
			again = again || sameFile(p, d.path)
		}
		if !again {
			done = append(done, d.path)
			scanFiles(ctx, d.from, d.path, add)
		}
	}
	sort.SliceStable(f.Models, func(i, j int) bool {
		a, b := f.Models[i], f.Models[j]
		if (a.Why == "") != (b.Why == "") {
			return a.Why == ""
		}
		return a.SizeGB > b.SizeGB
	})
	return f
}

func needGB(m FoundModel) float64 {
	if l, ok := findModel(m.tag); ok {
		return l.NeedGB
	}
	return m.SizeGB*1.15 + 0.6
}

// Recent general models that hold a conversation and can use tools.
var goodFamilies = regexp.MustCompile(`qwen-?_?3\.[5-9]|qwen-?_?4|qwen-?3-?vl|qwen-?3([^.\d]|$)|gemma-?_?4|gpt-?oss|ministral-?3|mistral-?small-?3|granite-?4|nemotron-?3|glm-?4\.7`)
var specialised = regexp.MustCompile(`embed|rerank|guard|coder|-base|ocr|translate|math|whisper|tts|draft|abliterat|uncensored`)

func goodModel(m FoundModel) bool {
	n := strings.ToLower(m.Name + " " + m.tag)
	return goodFamilies.MatchString(n) && !specialised.MatchString(n)
}

// bestFound returns a model worth using without asking, instead of a download.
// It must be recent, fit, and not be much smaller than what would be downloaded.
func bestFound(f Found, pick *Model) *FoundModel {
	var best *FoundModel
	for i := range f.Models {
		m := &f.Models[i]
		if !m.Good || !m.Fits {
			continue
		}
		if pick != nil {
			if m.tag == pick.Tag {
				return m
			}
			if m.SizeGB < pick.SizeGB*0.6 {
				continue
			}
		}
		if best == nil || m.SizeGB > best.SizeGB {
			best = m
		}
	}
	return best
}

func (m FoundModel) model() Model {
	if l, ok := findModel(m.tag); ok {
		return l
	}
	out := Model{Tag: m.tag, Name: m.Name, About: "From " + m.From + ", already on this computer.", SizeGB: m.SizeGB, NeedGB: needGB(m), Ctx: 8192, Small: m.SizeGB < 3}
	if m.SizeGB >= 5 {
		out.Ctx = 16384
	}
	return out
}

func ollamaStores(ctx context.Context) []string {
	roots := []string{os.Getenv("OLLAMA_MODELS"), homePath(".ollama", "models"), "/usr/share/ollama/.ollama/models"}
	if runtime.GOOS == "darwin" {
		out, _ := exec.CommandContext(ctx, "/bin/launchctl", "getenv", "OLLAMA_MODELS").Output()
		roots = append(roots, strings.TrimSpace(string(out)))
	}
	// A running Ollama can say where its models are when they were moved.
	e := &Engine{base: "http://127.0.0.1:11434"}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if list, err := e.models(qctx); err == nil {
		for _, m := range list[:min(5, len(list))] {
			var show struct{ Modelfile string }
			e.stream(qctx, "POST", "/api/show", map[string]any{"model": m.Name}, func(b []byte) error { return json.Unmarshal(b, &show) })
			if x := fromLine.FindStringSubmatch(show.Modelfile); x != nil {
				roots = append(roots, filepath.Dir(filepath.Dir(x[1])))
				break
			}
		}
	}
	out := []string{}
	for _, r := range roots {
		if r != "" && exists(filepath.Join(r, "blobs")) {
			out = append(out, r)
		}
	}
	return out
}

var fromLine = regexp.MustCompile(`(?m)^FROM "?(\S.*[/\\]blobs[/\\]sha256-[0-9a-f]{64})`)

type blobRef struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

type manifestFile struct {
	Config    blobRef
	Layers    []blobRef
	Manifests []blobRef
}

var digestForm = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func blobPath(root, digest string) (string, error) {
	if !digestForm.MatchString(digest) {
		return "", errors.New("unexpected file name in the model")
	}
	return filepath.Join(root, "blobs", strings.Replace(digest, ":", "-", 1)), nil
}

// manifestBlobs lists every file a stored model needs, including both builds
// when a model comes in more than one format.
func manifestBlobs(root string, data []byte, depth int) ([]blobRef, error) {
	var m manifestFile
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	var out []blobRef
	if len(m.Manifests) == 0 {
		return append(m.Layers, m.Config), nil
	}
	if depth > 0 {
		return nil, errors.New("unexpected model layout")
	}
	for _, c := range m.Manifests {
		p, err := blobPath(root, c.Digest)
		if err != nil {
			return nil, err
		}
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue // only the build this computer uses was downloaded
		}
		if err != nil {
			return nil, err
		}
		sub, err := manifestBlobs(root, b, depth+1)
		if err != nil {
			return nil, err
		}
		if !blobsPresent(root, sub) {
			continue
		}
		out = append(append(out, c), sub...)
	}
	if len(out) == 0 {
		return nil, errors.New("the model is not fully downloaded")
	}
	return out, nil
}

func blobsPresent(root string, refs []blobRef) bool {
	for _, r := range refs {
		p, err := blobPath(root, r.Digest)
		if err != nil {
			return false
		}
		if st, err := os.Stat(p); err != nil || r.Size > 0 && st.Size() != r.Size {
			return false
		}
	}
	return true
}

func scanOllama(root string, add func(FoundModel, string)) {
	for _, dir := range []string{"manifests-v2", "manifests"} {
		base := filepath.Join(root, dir)
		filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			part := strings.Split(filepath.ToSlash(rel), "/")
			if len(part) != 5 { // folder, host, owner, name, tag
				return nil
			}
			tag := part[3] + ":" + part[4]
			if part[2] != "library" {
				tag = part[2] + "/" + tag
			}
			official := part[1] == "ollama.com" || part[1] == "registry.ollama.ai"
			if !official {
				tag = part[1] + "/" + part[2] + "/" + part[3] + ":" + part[4]
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			refs, err := manifestBlobs(root, data, 0)
			m := FoundModel{Name: strings.TrimSuffix(tag, ":latest"), From: "Ollama", tag: tag, root: root, manifest: rel}
			var size int64
			counted := map[string]bool{}
			for _, r := range refs {
				if !counted[r.Digest] {
					counted[r.Digest] = true
					size += r.Size
				}
			}
			m.SizeGB = float64(size) / 1e9
			switch {
			case err == nil && size < 20e6:
				return nil // a cloud model: nothing is stored here
			case err != nil || !blobsPresent(root, refs):
				m.Why = "It is only partly downloaded."
			case strings.Contains(strings.ToLower(tag), "embed") || strings.Contains(tag, "minilm") || strings.HasPrefix(tag, "bge"):
				m.Why = "It is made for search, not for chat."
			}
			if l, ok := findModel(tag); ok {
				m.Name = l.Name
			}
			add(m, "ollama "+strings.ToLower(tag))
			return nil
		})
	}
}

type folder struct{ from, path string }

func modelFolders() []folder {
	cache, _ := os.UserCacheDir()
	conf, _ := os.UserConfigDir() // Application Support on a Mac, AppData\Roaming on Windows
	local := os.Getenv("LOCALAPPDATA")
	hf := homePath(".cache", "huggingface")
	if v := os.Getenv("HF_HOME"); v != "" {
		hf = v
	}
	lm := homePath(".lmstudio")
	if b, err := os.ReadFile(homePath(".lmstudio-home-pointer")); err == nil && strings.TrimSpace(string(b)) != "" {
		lm = strings.TrimSpace(string(b))
	}
	out := []folder{{"LM Studio", filepath.Join(lm, "models")}, {"LM Studio", homePath(".cache", "lm-studio", "models")}}
	var set struct {
		DownloadsFolder string `json:"downloadsFolder"`
	}
	if readJSON(filepath.Join(lm, "settings.json"), &set) == nil && set.DownloadsFolder != "" {
		out = append(out, folder{"LM Studio", set.DownloadsFolder})
	}
	out = append(out,
		folder{"Jan", filepath.Join(conf, "Jan", "data")}, folder{"Jan", homePath(".local", "share", "Jan", "data")}, folder{"Jan", homePath("jan")},
		folder{"GPT4All", filepath.Join(conf, "nomic.ai", "GPT4All")}, folder{"GPT4All", homePath(".local", "share", "nomic.ai", "GPT4All")},
		folder{"llama.cpp", filepath.Join(cache, "llama.cpp")}, folder{"llama.cpp", homePath(".cache", "llama.cpp")}, folder{"llama.cpp", os.Getenv("LLAMA_CACHE")},
		folder{"Hugging Face", filepath.Join(hf, "hub")},
		folder{"your models folder", homePath("models")}, folder{"your models folder", homePath("Models")})
	if local != "" {
		out = append(out, folder{"GPT4All", filepath.Join(local, "nomic.ai", "GPT4All")}, folder{"llama.cpp", filepath.Join(local, "llama.cpp")})
	}
	return out
}

var splitPart = regexp.MustCompile(`-(\d{5})-of-\d{5}\.gguf$`)

func scanFiles(ctx context.Context, from, root string, add func(FoundModel, string)) {
	if root == "" || !exists(root) {
		return
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	count := 0
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		count++
		if ctx.Err() != nil || count > 100000 {
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			if n := d.Name(); strings.Count(filepath.ToSlash(rel), "/") > 8 || n == "blobs" || n == ".git" || n == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		name := strings.ToLower(d.Name())
		real, rerr := filepath.EvalSymlinks(p) // Hugging Face keeps links to the real files
		if rerr != nil {
			return nil
		}
		if d.Name() == "config.json" {
			weights, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*.safetensors"))
			var size int64
			for _, w := range weights {
				if st, err := os.Stat(w); err == nil {
					size += st.Size()
				}
			}
			if size > 100e6 {
				add(FoundModel{Name: niceName(filepath.Dir(p)), From: from, SizeGB: float64(size) / 1e9, Why: "It is stored in a format this app can't load yet (MLX or Safetensors)."}, "dir "+filepath.Dir(real))
			}
			return nil
		}
		if !strings.HasSuffix(name, ".gguf") || strings.Contains(name, "mmproj") {
			return nil
		}
		if x := splitPart.FindStringSubmatch(name); x != nil && x[1] != "00001" {
			return nil
		}
		st, err := os.Stat(real)
		if err != nil {
			return nil
		}
		m := FoundModel{Name: strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())), From: from, SizeGB: float64(st.Size()) / 1e9, file: real}
		if strings.EqualFold(m.Name, "model") { // Jan calls every file model.gguf
			m.Name = filepath.Base(filepath.Dir(p))
		}
		info, err := readGGUF(real)
		switch {
		case err != nil:
			m.Why = "The file is incomplete or damaged."
		case splitPart.MatchString(name):
			m.Why = "It is split into several files, which this app can't load."
		case info["tokenizer.chat_template"] == "" || strings.Contains(info["general.architecture"], "bert"):
			m.Why = "It is not made for chat."
		}
		m.tag = "found/" + strings.Trim(clip(notSlug.ReplaceAllString(strings.ToLower(m.Name), "-"), 70), "-._") + ":latest"
		if near, _ := os.ReadDir(filepath.Dir(p)); m.Why == "" {
			for _, n := range near {
				if l := strings.ToLower(n.Name()); strings.Contains(l, "mmproj") && strings.HasSuffix(l, ".gguf") {
					m.vision, _ = filepath.EvalSymlinks(filepath.Join(filepath.Dir(p), n.Name()))
				}
			}
		}
		add(m, "file "+real)
		return nil
	})
}

var notSlug = regexp.MustCompile(`[^a-z0-9._-]+`)

// niceName turns a Hugging Face cache path back into the model's name.
func niceName(dir string) string {
	for _, p := range strings.Split(filepath.ToSlash(dir), "/") {
		if s, ok := strings.CutPrefix(p, "models--"); ok {
			return s[strings.LastIndex(s, "--")+2:]
		}
	}
	return filepath.Base(dir)
}

// readGGUF returns the text entries in a model file's header.
func readGGUF(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	bad := errors.New("not a model file")
	u32 := func() (v uint32, err error) { err = binary.Read(r, binary.LittleEndian, &v); return }
	u64 := func() (v uint64, err error) { err = binary.Read(r, binary.LittleEndian, &v); return }
	str := func(keep bool) (string, error) {
		n, err := u64()
		if err != nil || n > 16<<20 {
			return "", errors.Join(err, bad)
		}
		if !keep {
			_, err = r.Discard(int(n))
			return "", err
		}
		b := make([]byte, n)
		_, err = io.ReadFull(r, b)
		return string(b), err
	}
	magic := make([]byte, 4)
	if _, err := io.ReadFull(r, magic); err != nil || string(magic) != "GGUF" {
		return nil, bad
	}
	if v, err := u32(); err != nil || v < 2 || v > 10 {
		return nil, bad
	}
	tensors, err := u64()
	if err != nil || tensors > 1<<20 {
		return nil, bad
	}
	n, err := u64()
	if err != nil || n > 100000 {
		return nil, bad
	}
	width := map[uint32]int{0: 1, 1: 1, 2: 2, 3: 2, 4: 4, 5: 4, 6: 4, 7: 1, 10: 8, 11: 8, 12: 8}
	out := map[string]string{}
	for range n {
		key, err := str(true)
		if err != nil {
			return nil, err
		}
		typ, err := u32()
		if err != nil {
			return nil, err
		}
		switch {
		case typ == 8:
			if out[key], err = str(true); err != nil {
				return nil, err
			}
		case typ == 9:
			t, err1 := u32()
			c, err2 := u64()
			if err1 != nil || err2 != nil || c > 50<<20 {
				return nil, bad
			}
			if t == 8 {
				for range c {
					if _, err := str(false); err != nil {
						return nil, err
					}
				}
			} else if w := width[t]; w == 0 {
				return nil, bad
			} else if _, err := r.Discard(w * int(c)); err != nil {
				return nil, err
			}
		case width[typ] > 0:
			if _, err := r.Discard(width[typ]); err != nil {
				return nil, err
			}
		default:
			return nil, bad
		}
	}
	// The last piece must start inside the file, or the download never finished.
	var last uint64
	for range tensors {
		if _, err := str(false); err != nil {
			return nil, err
		}
		dims, err := u32()
		if err != nil || dims > 8 {
			return nil, bad
		}
		if _, err := r.Discard(int(dims)*8 + 4); err != nil {
			return nil, err
		}
		at, err := u64()
		if err != nil {
			return nil, err
		}
		last = max(last, at)
	}
	if st, err := f.Stat(); err != nil || tensors > 0 && last >= uint64(st.Size()) {
		return nil, bad
	}
	return out, nil
}

func sameFile(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// shareFile makes one more name for the same file, which takes no space and
// can't harm the original: deleting either name leaves the other. When the
// file is on another disk it is copied instead.
func shareFile(ctx context.Context, from, to string, moved func(int64)) error {
	st, err := os.Stat(from)
	if err != nil {
		return err
	}
	if have, err := os.Stat(to); err == nil && have.Size() == st.Size() {
		moved(st.Size())
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	os.Remove(to)
	if os.Link(from, to) == nil {
		moved(st.Size())
		return nil
	}
	if free := freeDisk(filepath.Dir(to)); free > 0 && uint64(st.Size())+spareDiskGB*1e9 > free {
		return errors.New("the model is on another disk and there is not enough free space to copy it")
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := to + ".copying"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, &meteredReader{ctx, in, moved})
	if err = errors.Join(err, out.Close()); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, to)
}

type meteredReader struct {
	ctx   context.Context
	r     io.Reader
	moved func(int64)
}

func (m *meteredReader) Read(b []byte) (int, error) {
	if m.ctx.Err() != nil {
		return 0, m.ctx.Err()
	}
	n, err := m.r.Read(b)
	m.moved(int64(n))
	return n, err
}

// adopt makes a found model usable by this app's engine.
func (e *Engine) adopt(ctx context.Context, m FoundModel, progress func(done, total int64)) error {
	store := filepath.Join(e.dir, "models")
	var done, total int64
	moved := func(n int64) { done += n; progress(min(done, total), total) }
	if m.root != "" {
		data, err := os.ReadFile(filepath.Join(m.root, m.manifest))
		if err != nil {
			return err
		}
		refs, err := manifestBlobs(m.root, data, 0)
		if err != nil {
			return err
		}
		for _, r := range refs {
			total += r.Size
		}
		for _, r := range refs {
			from, err := blobPath(m.root, r.Digest)
			if err != nil {
				return err
			}
			to, _ := blobPath(store, r.Digest)
			if err := shareFile(ctx, from, to, moved); err != nil {
				return err
			}
		}
		to := filepath.Join(store, m.manifest)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		os.Remove(to) // may be a link; never write through it
		return os.WriteFile(to, data, 0o644)
	}
	files := map[string]string{}
	parts := []string{m.file}
	if m.vision != "" {
		parts = append(parts, m.vision)
	}
	for _, p := range parts {
		if st, err := os.Stat(p); err == nil {
			total += st.Size()
		}
	}
	for _, p := range parts {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, &meteredReader{ctx, f, moved})
		f.Close()
		if err != nil {
			return err
		}
		digest := "sha256:" + hex.EncodeToString(h.Sum(nil))
		to, _ := blobPath(store, digest)
		if err := shareFile(ctx, p, to, func(int64) {}); err != nil {
			return err
		}
		files[filepath.Base(p)] = digest
	}
	return e.stream(ctx, "POST", "/api/create", map[string]any{"model": m.tag, "files": files}, func(b []byte) error {
		var r struct{ Error string }
		if json.Unmarshal(b, &r); r.Error != "" {
			return errors.New(r.Error)
		}
		return nil
	})
}

var versionForm = regexp.MustCompile(`version is (\d+)\.(\d+)\.(\d+)`)

func newEnough(out, least string) bool {
	x := versionForm.FindAllStringSubmatch(out, -1)
	y := versionForm.FindStringSubmatch("version is " + strings.TrimPrefix(least, "v"))
	if x == nil {
		return false
	}
	for i := 1; i < 4; i++ {
		a, _ := strconv.Atoi(x[len(x)-1][i])
		b, _ := strconv.Atoi(y[i])
		if a != b {
			return a > b
		}
	}
	return true
}

// installedEngine finds a recent Ollama that is already here, which saves
// downloading the engine again. It runs apart from the person's own copy.
func installedEngine(ctx context.Context) string {
	var tries []string
	switch runtime.GOOS {
	case "darwin":
		if a := findApp("Ollama"); a != "" {
			tries = append(tries, filepath.Join(a, "Contents", "Resources", "ollama"))
		}
	case "windows":
		if a := findApp("Ollama"); a != "" {
			tries = append(tries, filepath.Join(a, "ollama.exe"))
		}
	}
	tries = append(tries, findProgram("ollama"))
	for _, p := range tries {
		if p == "" || !exists(p) {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		cmd := exec.CommandContext(ctx, p, "-v")
		hideWindow(cmd)
		cmd.Env = append(os.Environ(), "OLLAMA_HOST=127.0.0.1:9") // ask the program, not a running server
		out, _ := cmd.CombinedOutput()
		cancel()
		if newEnough(string(out), fallbackEngine) {
			return p
		}
	}
	return ""
}
