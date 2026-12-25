package main

import "errors"

// Model is one step of the ladder, smallest first. Sizes were read from
// ollama.com/library on 24-25 December 2026. SizeGB is the larger of the
// published builds; NeedGB adds room for the conversation.
type Model struct {
	Tag    string  `json:"tag"`
	Name   string  `json:"name"`
	About  string  `json:"about"`
	SizeGB float64 `json:"sizeGB"`
	NeedGB float64 `json:"needGB"`
	Ctx    int     `json:"ctx"`
	Small  bool    `json:"small"` // gets the short tool list
}

var ladder = []Model{
	{"qwen3.5:0.8b", "Qwen 3.5 Mini", "Very light. Fine for short questions and simple rewriting.", 1.3, 2.0, 8192, true},
	{"qwen3.5:2b", "Qwen 3.5 Small", "Light and quick. Good for writing help and summaries.", 3.1, 3.8, 8192, true},
	{"qwen3.5:4b", "Qwen 3.5 Standard", "Good everyday helper that can use every tool.", 4.0, 5.2, 8192, false},
	{"qwen3.5:9b", "Qwen 3.5 Plus", "Strong all-rounder for writing, questions and pictures.", 7.6, 9.8, 16384, false},
	{"gemma4:12b", "Gemma 4 Large", "Careful, detailed answers and longer documents.", 8.0, 12.0, 16384, false},
	{"gemma4:26b-a4b-it-qat", "Gemma 4 Pro", "High quality answers at a good speed.", 16.0, 19.5, 32768, false},
	{"qwen3.6:35b", "Qwen 3.6 Max", "Excellent at hard questions, code and long tasks.", 23.0, 28.0, 32768, false},
	{"qwen4:35b-a3b", "Qwen 4 Max", "The most capable option here, for computers with lots of memory.", 37.0, 43.0, 32768, false},
}

func findModel(tag string) (Model, bool) {
	for _, m := range ladder {
		if m.Tag == tag {
			return m, true
		}
	}
	return Model{Tag: tag, Name: tag, Ctx: 8192, About: "Custom model"}, false
}

// budget is how many GB a model may use without squeezing the computer.
func budget(h Hardware) float64 {
	switch {
	case h.AppleSilicon && h.RAMGB <= 36:
		return h.RAMGB * 0.67 // what macOS lets the graphics side use
	case h.AppleSilicon:
		return h.RAMGB * 0.75
	case h.VRAMGB >= 5:
		return h.VRAMGB * 0.95
	}
	// Processor only: bigger models would fit but answer painfully slowly.
	return min(h.RAMGB*0.5, 5.5)
}

const engineDiskGB, spareDiskGB = 5, 5

func fitsDisk(m Model, h Hardware) bool {
	return m.SizeGB+engineDiskGB+spareDiskGB <= h.DiskFreeGB
}

func pickModel(h Hardware) (Model, error) {
	b, best := budget(h), -1
	for i, m := range ladder {
		if m.NeedGB <= b && fitsDisk(m, h) {
			best = i
		}
	}
	if best >= 0 {
		return ladder[best], nil
	}
	if !fitsDisk(ladder[0], h) {
		return Model{}, errors.New("There is not enough free disk space. Free up at least 12 GB, then try again.")
	}
	return ladder[0], nil
}

func smaller(tag string) (Model, bool) {
	for i, m := range ladder {
		if m.Tag == tag && i > 0 {
			return ladder[i-1], true
		}
	}
	return Model{}, false
}
