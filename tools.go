package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // Windows has no time zone list of its own

	"golang.org/x/net/html"
)

type args map[string]any

func (a args) str(k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

func (a args) num(k string) (float64, bool) {
	switch v := a[k].(type) {
	case float64:
		return v, true
	case string:
		f, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(v), ",", ""), 64)
		return f, err == nil
	}
	return 0, false
}

type Tool struct {
	Name, About string
	Params      map[string]string // name -> description; a leading * marks it required, # a number
	Basic       bool              // also offered to the smallest models
	Web         bool              // sends text to the internet
	Private     bool              // brings the person's own files or notes into the chat
	Ask         string            // permission group that must be granted first
	Label       func(args) string // what the person sees while it runs
	Run         func(context.Context, *App, args) (string, error)
}

func label(prefix, key string) func(args) string {
	return func(a args) string {
		if v := a.str(key); v != "" {
			return prefix + " " + clip(v, 160)
		}
		return prefix
	}
}

var tools = []Tool{
	{Name: "web_search", Basic: true, Web: true, About: "Search the web for current facts, news, prices or anything you are not sure about.",
		Params: map[string]string{"query": "*what to search for"}, Label: label("Searching the web for", "query"),
		Run: func(ctx context.Context, _ *App, a args) (string, error) { return webSearch(ctx, a.str("query")) }},
	{Name: "read_webpage", Web: true, About: "Read the text of a web page, for example a search result.",
		Params: map[string]string{"url": "*full address starting with https://"}, Label: label("Reading", "url"),
		Run: func(ctx context.Context, _ *App, a args) (string, error) { return readPage(ctx, a.str("url")) }},
	{Name: "get_weather", Basic: true, Web: true, About: "Current weather and a 5 day forecast for a place.",
		Params: map[string]string{"place": "*city name"}, Label: label("Checking the weather in", "place"),
		Run: func(ctx context.Context, _ *App, a args) (string, error) { return weather(ctx, a.str("place")) }},
	{Name: "calculator", Basic: true, About: "Work out arithmetic exactly. Always use this for sums, percentages, tips and splits.",
		Params: map[string]string{"expression": "*such as (48.50 + 12) * 1.2 or 15% of 80"}, Label: label("Calculating", "expression"),
		Run: func(_ context.Context, _ *App, a args) (string, error) {
			v, err := calculate(a.str("expression"))
			return a.str("expression") + " = " + number(v), err
		}},
	{Name: "convert_units", Basic: true, About: "Convert length, weight, volume, temperature, speed, area, data, energy or time.",
		Params: map[string]string{"value": "*#amount", "from": "*unit such as cups, lb, f, miles", "to": "*unit"},
		Label: func(a args) string {
			return "Converting " + a.str("value") + " " + a.str("from") + " to " + a.str("to")
		},
		Run: func(_ context.Context, _ *App, a args) (string, error) {
			v, ok := a.num("value")
			if !ok {
				return "", errors.New("value must be a number")
			}
			r, err := convert(v, a.str("from"), a.str("to"))
			return fmt.Sprintf("%s %s = %s %s", number(v), a.str("from"), number(math.Round(r*1e4)/1e4), a.str("to")), err
		}},
	{Name: "convert_currency", Web: true, About: "Convert money using European Central Bank daily rates.",
		Params: map[string]string{"amount": "*#amount", "from": "*3 letter code such as USD", "to": "*3 letter code such as EUR"},
		Label: func(a args) string {
			return "Converting " + a.str("amount") + " " + a.str("from") + " to " + a.str("to")
		},
		Run: currency},
	{Name: "date_and_time", About: "Current time in a time zone, or the days between today and a date.",
		Params: map[string]string{"timezone": "IANA name such as Asia/Tokyo", "date": "YYYY-MM-DD to count days to"},
		Label:  func(args) string { return "Checking the date and time" }, Run: dateTime},
	{Name: "set_reminder", Basic: true, About: "Remind the person at a time with a notification.",
		Params: map[string]string{"text": "*what to remind them about", "in_minutes": "#minutes from now", "at": "or local time as YYYY-MM-DD HH:MM"},
		Label:  label("Setting a reminder:", "text"), Run: setReminder},
	{Name: "todo_list", Basic: true, About: "Show, add to, tick off or remove from the person's to-do list.",
		Params: map[string]string{"action": "*show, add, done or remove", "item": "the to-do text"},
		Label:  label("Updating your to-dos:", "item"), Run: todoList},
	{Name: "save_note", Basic: true, About: "Save a note for the person.", Params: map[string]string{"text": "*the full note"},
		Label: func(args) string { return "Saving a note" },
		Run: func(_ context.Context, app *App, a args) (string, error) {
			if a.str("text") == "" {
				return "", errors.New("the note is empty")
			}
			return "Note saved.", app.store.edit(func(l *Life) { l.Notes = append(l.Notes, Note{newID(), a.str("text"), time.Now()}) })
		}},
	{Name: "search_notes", Private: true, About: "Look through the person's saved notes.", Params: map[string]string{"query": "words to look for, empty for the newest"},
		Label: label("Looking in your notes for", "query"), Run: searchNotes},
	{Name: "remember", About: "Remember a lasting fact about the person, such as a name, diet or preference, for all future chats.",
		Params: map[string]string{"fact": "*one short sentence"}, Label: label("Remembering:", "fact"),
		Run: func(_ context.Context, app *App, a args) (string, error) {
			f := clip(a.str("fact"), 300)
			if f == "" {
				return "", errors.New("nothing to remember")
			}
			return "Remembered.", app.store.edit(func(l *Life) { l.Memory = append(l.Memory, Note{newID(), f, time.Now()}) })
		}},
	{Name: "find_files", Private: true, Ask: "files", About: "Find files by name in the person's Documents, Desktop and Downloads.",
		Params: map[string]string{"name": "*part of the file name"}, Label: label("Looking for files named", "name"), Run: findFiles},
	{Name: "read_file", Private: true, Ask: "files", About: "Read a document found with find_files. Works with PDF, Word, Excel, PowerPoint and text.",
		Params: map[string]string{"path": "*full path from find_files"}, Label: label("Reading", "path"), Run: readFile},
	{Name: "save_document", About: "Create a file for the person in their Documents folder, for example a letter, list or table.",
		Params: map[string]string{"filename": "*name ending in .txt, .md, .csv or .html", "content": "*the full text of the file"},
		Label:  label("Saving", "filename"), Run: saveDocument},
	{Name: "open_on_computer", Ask: "always", About: "Open a website or, on a Mac, an app on the person's computer. Only when they ask for it.",
		Params: map[string]string{"target": "*https:// address or app name such as Calendar"}, Label: label("Opening", "target"),
		Run: func(_ context.Context, _ *App, a args) (string, error) {
			t := a.str("target")
			if isWebURL(t) {
				return "Opened " + t, openTarget(t)
			}
			if t == "" || strings.ContainsAny(t, "/\\:") || strings.HasPrefix(t, "-") {
				return "", errors.New("give a web address or a plain app name")
			}
			return "Opened " + t, openApp(t)
		}},
	{Name: "computer_info", About: "This computer's processor, memory and free disk space.",
		Label: func(args) string { return "Checking this computer" },
		Run: func(_ context.Context, app *App, _ args) (string, error) {
			b, err := json.Marshal(scanHardware(app.dir))
			return string(b), err
		}},
}

func findTool(name string) *Tool {
	for i := range tools {
		if tools[i].Name == name {
			return &tools[i]
		}
	}
	return nil
}

func toolSchemas(basicOnly bool) (out []any) {
	for _, t := range tools {
		if basicOnly && !t.Basic {
			continue
		}
		props, req := map[string]any{}, []string{}
		for k, d := range t.Params {
			typ := "string"
			if strings.HasPrefix(d, "*") {
				req, d = append(req, k), d[1:]
			}
			if strings.HasPrefix(d, "#") {
				typ, d = "number", d[1:]
			}
			props[k] = map[string]any{"type": typ, "description": d}
		}
		out = append(out, map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.About,
			"parameters": map[string]any{"type": "object", "properties": props, "required": req},
		}})
	}
	return
}

// webClient refuses addresses on this computer or the home network, so a web
// page can't trick the AI into poking at a router or another device.
var webClient = &http.Client{
	Timeout: 20 * time.Second,
	Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSHandshakeTimeout: 10 * time.Second,
		DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, addr string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return err
			}
			if !publicIP(net.ParseIP(host)) {
				return errors.New("that address is on a private network")
			}
			return nil
		}}).DialContext,
	},
}

func publicIP(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil && (v4[0] == 0 || v4[0] == 100 && v4[1]&0xc0 == 64) {
		return false
	}
	return true
}

func isWebURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

func get(ctx context.Context, u string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "DeskGoblin/1.0 (desktop assistant)")
	res, err := webClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, "", fmt.Errorf("could not connect: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err == nil && res.StatusCode != 200 {
		err = fmt.Errorf("the site answered %s", res.Status)
	}
	return b, res.Header.Get("Content-Type"), err
}

func getJSON(ctx context.Context, u string, v any) error {
	b, _, err := get(ctx, u)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

type hit struct{ Title, URL, Text string }

func webSearch(ctx context.Context, q string) (string, error) {
	if q == "" {
		return "", errors.New("the search is empty")
	}
	var hits []hit
	source := "DuckDuckGo"
	b, _, err := get(ctx, "https://html.duckduckgo.com/html/?q="+url.QueryEscape(q))
	if err == nil {
		hits = parseDuck(b)
	}
	if len(hits) == 0 {
		// The search page sometimes declines automated visits. Wikipedia always answers.
		source = "Wikipedia"
		var w struct {
			Query struct {
				Search []struct{ Title, Snippet string }
			}
		}
		if err := getJSON(ctx, "https://en.wikipedia.org/w/api.php?action=query&list=search&format=json&srlimit=5&srsearch="+url.QueryEscape(q), &w); err != nil {
			return "", fmt.Errorf("web search is not reachable right now: %w", err)
		}
		for _, s := range w.Query.Search {
			text, _ := htmlText(strings.NewReader(s.Snippet))
			hits = append(hits, hit{s.Title, "https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(s.Title, " ", "_")), text})
		}
	}
	if len(hits) == 0 {
		return "No results.", nil
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Results from %s:\n", source)
	for i, h := range hits[:min(6, len(hits))] {
		fmt.Fprintf(&out, "%d. %s\n%s\n%s\n", i+1, h.Title, h.URL, h.Text)
	}
	return out.String(), nil
}

func parseDuck(b []byte) (hits []hit) {
	doc, err := html.Parse(strings.NewReader(string(b)))
	if err != nil {
		return nil
	}
	attr := func(n *html.Node, k string) string {
		for _, a := range n.Attr {
			if a.Key == k {
				return a.Val
			}
		}
		return ""
	}
	var text func(*html.Node) string
	text = func(n *html.Node) string {
		if n.Type == html.TextNode {
			return n.Data
		}
		s := ""
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			s += text(c)
		}
		return s
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		class := " " + attr(n, "class") + " "
		if n.Type == html.ElementNode && strings.Contains(class, " result__a ") {
			link := attr(n, "href")
			if u, err := url.Parse(link); err == nil {
				if t := u.Query().Get("uddg"); t != "" {
					link = t
				}
			}
			if isWebURL(link) && !strings.Contains(link, "duckduckgo.com/y.js") { // skip ads
				hits = append(hits, hit{Title: strings.TrimSpace(text(n)), URL: link})
			}
		}
		if strings.Contains(class, " result__snippet ") && len(hits) > 0 && hits[len(hits)-1].Text == "" {
			hits[len(hits)-1].Text = strings.Join(strings.Fields(text(n)), " ")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return
}

func readPage(ctx context.Context, u string) (string, error) {
	if !strings.Contains(u, "://") {
		u = "https://" + u
	}
	if !isWebURL(u) {
		return "", errors.New("that is not a web address")
	}
	b, typ, err := get(ctx, u)
	if err != nil {
		return "", err
	}
	if strings.Contains(typ, "pdf") {
		t, err := documentText("page.pdf", b)
		return clip(t, 9000), err
	}
	if !strings.Contains(typ, "html") {
		t, err := documentText("page.txt", b)
		return clip(t, 9000), err
	}
	t, title := htmlText(strings.NewReader(string(b)))
	if t == "" {
		return "", errors.New("the page has no readable text")
	}
	return title + "\n" + clip(t, 9000), nil
}

func weather(ctx context.Context, place string) (string, error) {
	var g struct {
		Results []struct {
			Name, Country, Admin1 string
			Latitude, Longitude   float64
		}
	}
	if err := getJSON(ctx, "https://geocoding-api.open-meteo.com/v1/search?count=1&name="+url.QueryEscape(place), &g); err != nil {
		return "", err
	}
	if len(g.Results) == 0 {
		return "", errors.New("could not find a place called " + place)
	}
	p := g.Results[0]
	var w struct {
		Current struct {
			Temp  float64 `json:"temperature_2m"`
			Feels float64 `json:"apparent_temperature"`
			Hum   float64 `json:"relative_humidity_2m"`
			Wind  float64 `json:"wind_speed_10m"`
			Code  int     `json:"weather_code"`
		}
		Daily struct {
			Time []string
			Code []int     `json:"weather_code"`
			Max  []float64 `json:"temperature_2m_max"`
			Min  []float64 `json:"temperature_2m_min"`
			Rain []float64 `json:"precipitation_probability_max"`
		}
	}
	u := fmt.Sprintf("https://api.open-meteo.com/v1/forecast?latitude=%f&longitude=%f&timezone=auto&forecast_days=5&current=temperature_2m,apparent_temperature,relative_humidity_2m,wind_speed_10m,weather_code&daily=weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max", p.Latitude, p.Longitude)
	if err := getJSON(ctx, u, &w); err != nil {
		return "", err
	}
	c, d := w.Current, w.Daily
	var out strings.Builder
	temp := func(v float64) string { return fmt.Sprintf("%.0f°C (%.0f°F)", v, v*9/5+32) }
	fmt.Fprintf(&out, "%s, %s %s. Now: %s, %s, feels like %s, humidity %.0f%%, wind %.0f km/h.\n", p.Name, p.Admin1, p.Country, sky(c.Code), temp(c.Temp), temp(c.Feels), c.Hum, c.Wind)
	for i := range d.Time {
		if i < len(d.Code) && i < len(d.Max) && i < len(d.Min) && i < len(d.Rain) {
			fmt.Fprintf(&out, "%s: %s, %s to %s, %.0f%% chance of rain\n", d.Time[i], sky(d.Code[i]), temp(d.Min[i]), temp(d.Max[i]), d.Rain[i])
		}
	}
	return out.String(), nil
}

func sky(code int) string {
	switch {
	case code == 0:
		return "clear"
	case code <= 2:
		return "partly cloudy"
	case code == 3:
		return "overcast"
	case code <= 48:
		return "fog"
	case code <= 57:
		return "drizzle"
	case code <= 67:
		return "rain"
	case code <= 77:
		return "snow"
	case code <= 82:
		return "rain showers"
	case code <= 86:
		return "snow showers"
	}
	return "thunderstorms"
}

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

func currency(ctx context.Context, _ *App, a args) (string, error) {
	v, ok := a.num("amount")
	from, to := strings.ToUpper(a.str("from")), strings.ToUpper(a.str("to"))
	if !ok || !currencyCode.MatchString(from) || !currencyCode.MatchString(to) {
		return "", errors.New("give a number and two 3 letter currency codes")
	}
	if from == to {
		return fmt.Sprintf("%s %s", number(v), to), nil
	}
	var r struct {
		Date  string
		Rates map[string]float64
	}
	if err := getJSON(ctx, "https://api.frankfurter.dev/v1/latest?base="+from+"&symbols="+to, &r); err != nil {
		return "", err
	}
	rate, ok := r.Rates[to]
	if !ok {
		return "", errors.New("no rate for that currency")
	}
	return fmt.Sprintf("%s %s = %.2f %s (rate %s from %s)", number(v), from, v*rate, to, number(rate), r.Date), nil
}

func dateTime(_ context.Context, _ *App, a args) (string, error) {
	now := time.Now()
	if z := a.str("timezone"); z != "" {
		loc, err := time.LoadLocation(z)
		if err != nil {
			return "", errors.New("unknown time zone, use a name such as Europe/Paris")
		}
		now = now.In(loc)
	}
	out := now.Format("Monday 2 January 2006, 15:04 MST")
	if d := a.str("date"); d != "" {
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			return "", errors.New("write the date as YYYY-MM-DD")
		}
		today, _ := time.Parse("2006-01-02", now.Format("2006-01-02"))
		n := int(math.Round(t.Sub(today).Hours() / 24))
		out += fmt.Sprintf(". %s is a %s, %d days from today", d, t.Weekday(), n)
	}
	return out, nil
}

func setReminder(_ context.Context, app *App, a args) (string, error) {
	at := time.Time{}
	if m, ok := a.num("in_minutes"); ok && m > 0 {
		at = time.Now().Add(time.Duration(m * float64(time.Minute)))
	} else if s := strings.Replace(a.str("at"), "T", " ", 1); s != "" {
		for _, f := range []string{"2006-01-02 15:04", "2006-01-02 15:04:05"} {
			if t, err := time.ParseInLocation(f, s, time.Local); err == nil {
				at = t
			}
		}
	}
	if a.str("text") == "" || at.IsZero() {
		return "", errors.New("give the text, and either in_minutes or at as YYYY-MM-DD HH:MM")
	}
	if !at.After(time.Now()) {
		return "", errors.New("that time has already passed. It is now " + time.Now().Format("2006-01-02 15:04"))
	}
	err := app.store.edit(func(l *Life) { l.Reminders = append(l.Reminders, Reminder{newID(), a.str("text"), at, false}) })
	return "Reminder set for " + at.Format("Monday 2 January 15:04") + ". It works while the computer is on.", err
}

func todoList(_ context.Context, app *App, a args) (string, error) {
	item := a.str("item")
	action := strings.ToLower(a.str("action"))
	if action != "show" && action != "" && item == "" {
		return "", errors.New("say which item")
	}
	found := true
	match := func(l *Life, f func(i int)) {
		found = false
		for _, exact := range []bool{true, false} {
			for i, t := range l.Todos {
				x, y := strings.ToLower(t.Text), strings.ToLower(item)
				if x == y || !exact && strings.Contains(x, y) {
					found = true
					f(i)
					return
				}
			}
		}
	}
	err := app.store.edit(func(l *Life) {
		switch action {
		case "add":
			l.Todos = append(l.Todos, Todo{ID: newID(), Text: item})
		case "done":
			match(l, func(i int) { l.Todos[i].Done = true })
		case "remove":
			match(l, func(i int) { l.Todos = append(l.Todos[:i], l.Todos[i+1:]...) })
		}
	})
	if err != nil {
		return "", err
	}
	out := "The to-do list is now:\n"
	for _, t := range app.store.life().Todos {
		box := "[ ] "
		if t.Done {
			box = "[x] "
		}
		out += box + t.Text + "\n"
	}
	if !found {
		return "", errors.New("no to-do matches " + item + ". " + out)
	}
	return out, nil
}

func searchNotes(_ context.Context, app *App, a args) (string, error) {
	notes, want := app.store.life().Notes, words(a.str("query"))
	out := ""
	n := 0
	for i := len(notes) - 1; i >= 0 && n < 8; i-- {
		t := strings.ToLower(notes[i].Text)
		ok := len(want) == 0
		for _, w := range want {
			ok = ok || strings.Contains(t, w)
		}
		if ok {
			n++
			out += notes[i].Time.Format("2 Jan 2006: ") + clip(notes[i].Text, 1500) + "\n---\n"
		}
	}
	if out == "" {
		out = "No matching notes."
	}
	return out, nil
}

func findFiles(ctx context.Context, _ *App, a args) (string, error) {
	want := words(a.str("name"))
	if len(want) == 0 {
		return "", errors.New("give part of a file name")
	}
	var out []string
	seen := 0
	for _, root := range userFolders() {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			seen++
			if len(out) >= 30 || seen > 200000 || ctx.Err() != nil {
				return filepath.SkipAll
			}
			if err != nil {
				return nil
			}
			if p != root && strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			n := strings.ToLower(d.Name())
			for _, w := range want {
				if !strings.Contains(n, w) {
					return nil
				}
			}
			if i, err := d.Info(); err == nil {
				out = append(out, fmt.Sprintf("%s (%d KB, changed %s)", p, i.Size()/1024+1, i.ModTime().Format("2 Jan 2006")))
			}
			return nil
		})
	}
	if len(out) == 0 {
		return "No files with that name in Documents, Desktop or Downloads.", nil
	}
	return strings.Join(out, "\n"), nil
}

func readFile(_ context.Context, _ *App, a args) (string, error) {
	p, err := filepath.EvalSymlinks(a.str("path"))
	if err != nil {
		return "", errors.New("that file does not exist. Use find_files first")
	}
	ok := false
	for _, root := range userFolders() {
		if r, err := filepath.EvalSymlinks(root); err == nil {
			if rel, err := filepath.Rel(r, p); err == nil && filepath.IsLocal(rel) && !strings.HasPrefix(rel, ".") && !strings.Contains(filepath.ToSlash(rel), "/.") {
				ok = true
			}
		}
	}
	if !ok {
		return "", errors.New("only files in Documents, Desktop and Downloads can be read")
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return "", errors.New("that is not a file")
	}
	if st.Size() > maxFile {
		return "", errors.New("that file is too big")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return documentText(p, b)
}

var badName = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]+`)

func saveDocument(_ context.Context, _ *App, a args) (string, error) {
	name := strings.Trim(badName.ReplaceAllString(a.str("filename"), " "), " .")
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".txt", ".md", ".csv", ".html":
	default: // never write anything the computer could run
		name, ext = name+".txt", ".txt"
	}
	if strings.TrimSuffix(name, ext) == "" || a.str("content") == "" {
		return "", errors.New("give a file name and the content")
	}
	dir := outputDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	base := clip(strings.TrimSuffix(name, filepath.Ext(name)), 100)
	for i := 1; i < 1000; i++ {
		p := filepath.Join(dir, base+ext)
		if i > 1 {
			p = filepath.Join(dir, fmt.Sprintf("%s %d%s", base, i, ext))
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644) // never overwrites
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(a.str("content") + "\n")
		return "Saved to " + p, errors.Join(err, f.Close())
	}
	return "", errors.New("too many files with that name")
}
