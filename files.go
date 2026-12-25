package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"golang.org/x/net/html"
)

const maxFile = 30 << 20

// documentText turns a file into plain text.
func documentText(name string, b []byte) (text string, err error) {
	defer func() { // the PDF reader can panic on damaged files
		if recover() != nil {
			err = errors.New("this file looks damaged and could not be read")
		}
	}()
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		text, err = pdfText(b)
	case ".docx":
		text, err = officeText(b, func(n string) bool { return n == "word/document.xml" })
	case ".pptx":
		text, err = officeText(b, func(n string) bool { return strings.HasPrefix(n, "ppt/slides/slide") })
	case ".odt":
		text, err = officeText(b, func(n string) bool { return n == "content.xml" })
	case ".xlsx":
		text, err = sheetText(b)
	case ".html", ".htm":
		text, _ = htmlText(bytes.NewReader(b))
	default:
		if bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
			return "", errors.New("this kind of file can't be read. Try PDF, Word, Excel, PowerPoint or a text file")
		}
		text = string(b)
	}
	if err == nil && strings.TrimSpace(text) == "" {
		err = errors.New("no text was found. If it is a scan, add it as a picture instead")
	}
	return strings.TrimSpace(text), err
}

func pdfText(b []byte) (string, error) {
	r, err := pdf.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return "", errors.New("this PDF could not be opened. It may be locked with a password")
	}
	var out strings.Builder
	for i := 1; i <= r.NumPage(); i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		// Text is kept in the order it was written, which is nearly always reading order.
		var last pdf.Text
		for j, t := range p.Content().Text {
			switch gap := t.X - last.X - last.W; {
			case j == 0:
			case math.Abs(t.Y-last.Y) > max(t.FontSize, 4)*0.5:
				out.WriteByte('\n')
			case gap > t.FontSize*0.2 && t.S != " " && last.S != " ":
				out.WriteByte(' ')
			}
			out.WriteString(t.S)
			last = t
		}
		out.WriteByte('\n')
	}
	return out.String(), nil
}

func eachPart(b []byte, want func(string) bool, f func(name string, r io.Reader) error) error {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return errors.New("this document could not be opened. It may be damaged or locked")
	}
	files := z.File
	sort.SliceStable(files, func(i, j int) bool { // slide2 before slide10
		a, b := files[i].Name, files[j].Name
		return len(a) < len(b) || len(a) == len(b) && a < b
	})
	for _, zf := range files {
		if !want(zf.Name) {
			continue
		}
		r, err := zf.Open()
		if err != nil {
			return err
		}
		err = f(zf.Name, io.LimitReader(r, 100<<20))
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func officeText(b []byte, want func(string) bool) (string, error) {
	var out strings.Builder
	err := eachPart(b, want, func(_ string, r io.Reader) error {
		d := xml.NewDecoder(r)
		for {
			t, err := d.Token()
			if err == io.EOF {
				out.WriteByte('\n')
				return nil
			}
			if err != nil {
				return err
			}
			switch t := t.(type) {
			case xml.CharData:
				out.Write(t)
			case xml.StartElement:
				if t.Name.Local == "tab" {
					out.WriteByte('\t')
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "p", "br", "h":
					out.WriteByte('\n')
				case "tc":
					out.WriteString(" | ")
				}
			}
		}
	})
	return out.String(), err
}

func sheetText(b []byte) (string, error) {
	var shared []string
	err := eachPart(b, func(n string) bool { return n == "xl/sharedStrings.xml" }, func(_ string, r io.Reader) error {
		var s struct {
			SI []struct {
				T string `xml:"t"`
				R []struct {
					T string `xml:"t"`
				} `xml:"r"`
			} `xml:"si"`
		}
		err := xml.NewDecoder(r).Decode(&s)
		for _, i := range s.SI {
			t := i.T
			for _, r := range i.R {
				t += r.T
			}
			shared = append(shared, t)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	var out strings.Builder
	n := 0
	err = eachPart(b, func(n string) bool { return strings.HasPrefix(n, "xl/worksheets/sheet") }, func(_ string, r io.Reader) error {
		n++
		fmt.Fprintf(&out, "Sheet %d\n", n)
		var s struct {
			Rows []struct {
				C []struct {
					T  string `xml:"t,attr"`
					V  string `xml:"v"`
					IS string `xml:"is>t"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := xml.NewDecoder(r).Decode(&s); err != nil {
			return err
		}
		for _, row := range s.Rows {
			for i, c := range row.C {
				if i > 0 {
					out.WriteString(" | ")
				}
				v := c.V + c.IS
				var k int
				if c.T == "s" {
					if _, err := fmt.Sscan(c.V, &k); err == nil && k >= 0 && k < len(shared) {
						v = shared[k]
					}
				}
				out.WriteString(v)
			}
			out.WriteByte('\n')
		}
		return nil
	})
	return out.String(), err
}

var blankLines = regexp.MustCompile(`\n\s*\n\s*`)

func htmlText(r io.Reader) (text, title string) {
	doc, err := html.Parse(r)
	if err != nil {
		return "", ""
	}
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			if t := strings.Join(strings.Fields(n.Data), " "); t != "" {
				out.WriteString(t + " ")
			}
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "svg", "nav", "footer", "header", "form", "iframe", "template":
				return
			case "title":
				if n.FirstChild != nil && title == "" {
					title = strings.TrimSpace(n.FirstChild.Data)
				}
				return
			case "p", "div", "br", "li", "tr", "h1", "h2", "h3", "h4", "article", "section":
				out.WriteByte('\n')
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return strings.TrimSpace(blankLines.ReplaceAllString(out.String(), "\n")), title
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// relevantParts shortens a long document to the parts that best match the
// question, or to an even spread when nothing matches, as with "summarise this".
func relevantParts(text, question string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	const size = 1200
	var parts []string
	for rest := text; rest != ""; {
		p := clip(rest, size)
		if len(p) < len(rest) {
			if i := strings.LastIndexAny(p, "\n. "); i > size/2 {
				p = p[:i+1]
			}
		}
		parts, rest = append(parts, p), rest[len(p):]
	}
	seen := map[string]int{}
	sets := make([]map[string]bool, len(parts))
	for i, p := range parts {
		sets[i] = map[string]bool{}
		for _, w := range words(p) {
			if !sets[i][w] {
				sets[i][w] = true
				seen[w]++
			}
		}
	}
	score := make([]float64, len(parts))
	matched := false
	for _, w := range words(question) {
		// Words found in most parts say nothing about where to look.
		if len(w) < 3 || seen[w] == 0 || seen[w]*3 > len(parts) {
			continue
		}
		matched = true
		for i := range parts {
			if sets[i][w] {
				score[i] += 1 / float64(seen[w])
			}
		}
	}
	n := max(1, min(limit/size, len(parts)))
	keep := map[int]bool{0: true}
	if matched {
		order := make([]int, len(parts))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(i, j int) bool { return score[order[i]] > score[order[j]] })
		for _, i := range order {
			if len(keep) >= n {
				break
			}
			keep[i] = true
		}
	} else {
		for i := 0; i < n; i++ {
			keep[i*len(parts)/n] = true
		}
	}
	var out strings.Builder
	last := -1
	for i, p := range parts {
		if keep[i] {
			if i != last+1 {
				out.WriteString("\n[...]\n")
			}
			out.WriteString(p)
			last = i
		}
	}
	return clip(out.String(), limit), true
}
