package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type toolCall struct {
	ID       string `json:"id,omitempty"`
	Function struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	} `json:"function"`
}

type llmMessage struct {
	Role      string     `json:"role"`
	Content   string     `json:"content"`
	Thinking  string     `json:"thinking,omitempty"`
	Images    []string   `json:"images,omitempty"`
	ToolCalls []toolCall `json:"tool_calls,omitempty"`
	ToolName  string     `json:"tool_name,omitempty"`
	ToolID    string     `json:"tool_call_id,omitempty"`
}

type chatChunk struct {
	Message      llmMessage `json:"message"`
	Done         bool       `json:"done"`
	DoneReason   string     `json:"done_reason"`
	EvalCount    int        `json:"eval_count"`
	EvalDuration int64      `json:"eval_duration"`
	Error        string     `json:"error"`
}

var llmClient = &http.Client{Transport: &http.Transport{}} // local only, so no proxy

// stream posts JSON and calls each for every line that comes back.
func (e *Engine) stream(ctx context.Context, method, path string, body any, each func([]byte) error) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, method, e.url()+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := llmClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		var e struct{ Error string }
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
		json.Unmarshal(b, &e)
		if e.Error == "" {
			e.Error = res.Status
		}
		return errors.New(e.Error)
	}
	s := bufio.NewScanner(res.Body)
	s.Buffer(make([]byte, 64<<10), 16<<20)
	for s.Scan() {
		if len(bytes.TrimSpace(s.Bytes())) == 0 || each == nil {
			continue
		}
		if err := each(s.Bytes()); err != nil {
			return err
		}
	}
	return s.Err()
}

type chatRequest struct {
	Model     string         `json:"model"`
	Messages  []llmMessage   `json:"messages"`
	Tools     []any          `json:"tools,omitempty"`
	Think     *bool          `json:"think,omitempty"`
	Options   map[string]any `json:"options,omitempty"`
	KeepAlive string         `json:"keep_alive,omitempty"`
	Stream    bool           `json:"stream"`
}

func (e *Engine) chat(ctx context.Context, r chatRequest, each func(chatChunk) error) error {
	r.Stream, r.KeepAlive = true, "30m"
	run := func() error {
		done := false
		err := e.stream(ctx, "POST", "/api/chat", r, func(line []byte) error {
			var c chatChunk
			if err := json.Unmarshal(line, &c); err != nil {
				return err
			}
			if c.Error != "" {
				return errors.New(c.Error)
			}
			done = done || c.Done
			return each(c)
		})
		if err == nil && !done {
			err = errors.New("the AI engine stopped in the middle of an answer")
		}
		return err
	}
	err := run()
	// Some models have no thinking switch or no tool support; use what they do have.
	for i := 0; i < 2 && err != nil; i++ {
		switch msg := err.Error(); {
		case r.Think != nil && strings.Contains(msg, "think"):
			r.Think = nil
		case r.Tools != nil && strings.Contains(msg, "does not support tools"):
			r.Tools = nil
		default:
			return err
		}
		err = run()
	}
	return err
}

func (e *Engine) hasModel(ctx context.Context, tag string) bool {
	return e.stream(ctx, "POST", "/api/show", map[string]any{"model": tag}, nil) == nil
}

func (e *Engine) deleteModel(ctx context.Context, tag string) error {
	return e.stream(ctx, "DELETE", "/api/delete", map[string]any{"model": tag}, nil)
}

type installed struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func (e *Engine) models(ctx context.Context) ([]installed, error) {
	var out struct{ Models []installed }
	err := e.stream(ctx, "GET", "/api/tags", nil, func(b []byte) error { return json.Unmarshal(b, &out) })
	return out.Models, err
}

type notFoundError struct{ msg string }

func (n notFoundError) Error() string { return n.msg }

// pull downloads a model. The engine checks every part and resumes where it stopped.
func (e *Engine) pull(ctx context.Context, tag string, progress func(done, total int64)) error {
	type layer struct{ done, total int64 }
	var err error
	for try := 0; try < 10; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retryWait(try)):
			}
			if err := e.ensure(ctx); err != nil {
				return err
			}
		}
		layers, success := map[string]layer{}, false
		err = e.stream(ctx, "POST", "/api/pull", map[string]any{"model": tag, "stream": true}, func(line []byte) error {
			var p struct {
				Status, Digest, Error string
				Total, Completed      int64
			}
			if err := json.Unmarshal(line, &p); err != nil {
				return err
			}
			if p.Error != "" {
				return errors.New(p.Error)
			}
			success = success || p.Status == "success"
			if p.Digest != "" {
				layers[p.Digest] = layer{p.Completed, p.Total}
				var d, t int64
				for _, l := range layers {
					d, t = d+l.done, t+l.total
				}
				progress(d, t)
			}
			return nil
		})
		if err == nil && success {
			return nil
		}
		if err == nil {
			err = errors.New("the model download stopped early")
		}
		if m := err.Error(); strings.Contains(m, "not exist") || strings.Contains(m, "not found") || strings.Contains(m, "newer version") {
			return notFoundError{m}
		}
		if strings.Contains(err.Error(), "no space") {
			return errors.New("the disk is full. Free up some space, then try again")
		}
	}
	return fmt.Errorf("the model download kept stopping: %w", err)
}

// benchmark proves the model really answers and measures its speed in tokens per second.
func (e *Engine) benchmark(ctx context.Context, m Model) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	off := false
	var speed float64
	var text strings.Builder
	err := e.chat(ctx, chatRequest{
		Model:    m.Tag,
		Messages: []llmMessage{{Role: "user", Content: "Write three short sentences about the sea."}},
		Think:    &off,
		Options:  map[string]any{"num_ctx": m.Ctx, "num_predict": 80},
	}, func(c chatChunk) error {
		text.WriteString(c.Message.Content + c.Message.Thinking)
		if c.Done && c.EvalDuration > 0 {
			speed = float64(c.EvalCount) / (float64(c.EvalDuration) / 1e9)
		}
		return nil
	})
	if err == nil && strings.TrimSpace(text.String()) == "" {
		err = errors.New("the model gave an empty answer")
	}
	return speed, err
}
