package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, path string, b []byte) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func ggufFile(kv map[string]string) []byte {
	var b bytes.Buffer
	str := func(s string) { binary.Write(&b, binary.LittleEndian, uint64(len(s))); b.WriteString(s) }
	b.WriteString("GGUF")
	binary.Write(&b, binary.LittleEndian, uint32(3))
	binary.Write(&b, binary.LittleEndian, uint64(0))
	binary.Write(&b, binary.LittleEndian, uint64(len(kv)+1))
	str("tokens") // a list of text, which comes before the part we need
	binary.Write(&b, binary.LittleEndian, []uint32{9, 8})
	binary.Write(&b, binary.LittleEndian, uint64(2))
	str("a")
	str("b")
	for k, v := range kv {
		str(k)
		binary.Write(&b, binary.LittleEndian, uint32(8))
		str(v)
	}
	return b.Bytes()
}

// store writes an Ollama model made of sparse files with the right sizes.
func store(t *testing.T, root, dir, name string, gb float64, list bool) {
	blob := func(b []byte) string {
		s := sha256.Sum256(b)
		d := hex.EncodeToString(s[:])
		put(t, filepath.Join(root, "blobs", "sha256-"+d), b)
		return "sha256:" + d
	}
	weights := strings.Repeat("0", 56) + hex.EncodeToString([]byte(name + "xxxx")[:4])
	p := filepath.Join(root, "blobs", "sha256-"+weights)
	put(t, p, nil)
	os.Truncate(p, int64(gb*1e9))
	m, _ := json.Marshal(map[string]any{"config": blobRef{"", blob([]byte("{}")), 2}, "layers": []blobRef{{"application/vnd.ollama.image.model", "sha256:" + weights, int64(gb * 1e9)}}})
	if list {
		m, _ = json.Marshal(map[string]any{"manifests": []blobRef{{Digest: "sha256:" + strings.Repeat("f", 64)}, {Digest: blob(m)}}})
	}
	put(t, filepath.Join(root, dir, filepath.FromSlash(name)), m)
}

func TestScanFindsOtherApps(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(v, home)
	}
	for _, v := range []string{"OLLAMA_MODELS", "HF_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "LLAMA_CACHE"} {
		t.Setenv(v, "")
	}
	ollama := filepath.Join(home, ".ollama", "models")
	store(t, ollama, "manifests-v2", "ollama.com/library/qwen3.5/9b", 6.6, true)
	store(t, ollama, "manifests", "registry.ollama.ai/library/llama2/13b", 7.4, false)
	store(t, ollama, "manifests", "registry.ollama.ai/library/nomic-embed-text/latest", .3, false)
	store(t, ollama, "manifests", "registry.ollama.ai/library/partial/latest", 1, false)
	os.Remove(filepath.Join(ollama, "blobs", "sha256-"+strings.Repeat("0", 56)+hex.EncodeToString([]byte("regi"))))
	chat := ggufFile(map[string]string{"general.architecture": "gemma4", "tokenizer.chat_template": "{{x}}"})
	lm := filepath.Join(home, ".lmstudio", "models", "pub", "gemma-4-12b")
	put(t, filepath.Join(lm, "gemma-4-12b-it-Q4.gguf"), chat)
	put(t, filepath.Join(lm, "mmproj-gemma.gguf"), chat)
	put(t, filepath.Join(lm, "big-00001-of-00002.gguf"), append(chat, 1))
	put(t, filepath.Join(lm, "big-00002-of-00002.gguf"), append(chat, 2))
	hf := filepath.Join(home, ".cache", "huggingface", "hub", "models--org--tiny-gguf")
	put(t, filepath.Join(hf, "blobs", "abc"), chat)
	os.MkdirAll(filepath.Join(hf, "snapshots", "1"), 0o755)
	os.Symlink("../../blobs/abc", filepath.Join(hf, "snapshots", "1", "tiny.gguf"))

	f := scanFound(context.Background(), Hardware{AppleSilicon: true, RAMGB: 16, DiskFreeGB: 100}, "")
	got := map[string]FoundModel{}
	for _, m := range f.Models {
		got[m.Name] = m
	}
	q := got["Qwen 3.5 Plus"]
	if q.Why != "" || !q.Good || !q.Fits || q.tag != "qwen3.5:9b" {
		t.Errorf("qwen: %+v", q)
	}
	if g := got["gemma-4-12b-it-Q4"]; g.Why != "" || !g.Good || g.vision == "" || g.From != "LM Studio" {
		t.Errorf("gemma: %+v", g)
	}
	if got["tiny"].Why != "" || got["tiny"].From != "Hugging Face" || got["big-00001-of-00002"].Why == "" || got["nomic-embed-text"].Why == "" || got["llama2:13b"].Good || len(f.Models) < 6 {
		t.Errorf("%+v", f.Models)
	}
	for n := range got {
		if strings.Contains(n, "00002-of") || strings.Contains(n, "mmproj") {
			t.Errorf("%s should not be listed", n)
		}
	}
	// Reuse shares the files, and the originals survive removal.
	e := &Engine{dir: t.TempDir()}
	if err := e.adopt(context.Background(), q, func(int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	ours := filepath.Join(e.dir, "models")
	n := 0
	links, _ := filepath.Glob(filepath.Join(ours, "blobs", "*"))
	for _, p := range links {
		if sameFile(p, filepath.Join(ollama, "blobs", filepath.Base(p))) {
			n++
		}
	}
	if n != 3 {
		t.Errorf("%d files are shared, want 3", n)
	}
	os.RemoveAll(ours)
	if again := scanFound(context.Background(), Hardware{}, ""); len(again.Models) != len(f.Models) {
		t.Error("removing our copy changed the other app's models")
	}
}

func TestBestFound(t *testing.T) {
	pick, _ := findModel("qwen3.5:9b")
	m := func(name string, gb float64) FoundModel {
		x := FoundModel{Name: name, SizeGB: gb, Fits: gb < 9}
		x.Good = goodModel(x)
		return x
	}
	for _, c := range []struct {
		have []FoundModel
		want string
	}{
		{[]FoundModel{m("gemma4:12b", 8), m("llama2:13b", 7.4)}, "gemma4:12b"},
		{[]FoundModel{m("llama2:13b", 7.4)}, ""},   // too old
		{[]FoundModel{m("qwen3.5:2b", 2.7)}, ""},   // much weaker than the download
		{[]FoundModel{m("gpt-oss:20b", 14)}, ""},   // does not fit
		{[]FoundModel{m("qwen3-coder-7b", 7)}, ""}, // specialised
		{[]FoundModel{m("Qwen3-8B-GGUF", 5)}, "Qwen3-8B-GGUF"},
	} {
		got := ""
		if b := bestFound(Found{Models: c.have}, &pick); b != nil {
			got = b.Name
		}
		if got != c.want {
			t.Errorf("%v: got %q, want %q", c.have[0].Name, got, c.want)
		}
	}
	for v, want := range map[string]bool{"ollama version is 0.40.9": true, "Warning: client version is 0.41.0": true, "ollama version is 0.12.3": false, "ollama version is 0.12.3\nWarning: client version is 1.0.0": true, "": false} {
		if newEnough(v, fallbackEngine) != want {
			t.Errorf("%q: want %v", v, want)
		}
	}
}

func TestReusedModelGivesWay(t *testing.T) {
	f := &fakeEngine{speed: map[string]int{"qwen3.5:9b": 2, "qwen3.5:4b": 30}}
	a := testApp(t, f)
	p, _ := findModel("qwen3.5:4b")
	a.pick = &p
	m, _ := findModel("qwen3.5:9b")
	if err := a.runSetup(context.Background(), m, &FoundModel{tag: m.Tag, root: "/gone", manifest: "x"}, true); err != nil || a.cfg.Model != p.Tag {
		t.Errorf("got %s, %v", a.cfg.Model, err)
	}
}
