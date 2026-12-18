package core

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ExtractPagesAuto extracts text using the best extractor available:
// poppler's pdftotext -bbox-layout (word coordinates, excellent line
// fidelity) when installed, falling back to the built-in Go extractor.
func ExtractPagesAuto(pdfPath string, pdfBytes []byte) ([]PageText, error) {
	if pdftotext, err := exec.LookPath("pdftotext"); err == nil {
		pages, err := extractViaPoppler(pdftotext, pdfPath, pdfBytes)
		if err == nil && len(pages) > 0 {
			return pages, nil
		}
	}
	return ExtractPages(pdfBytes)
}

// extractViaPoppler runs `pdftotext -bbox-layout` and converts the XHTML
// output into PageText (lines reconstructed from word boxes; words normalized
// to bottom-up PDF coordinates for consistent table/heading detection).
func extractViaPoppler(pdftotext, pdfPath string, pdfBytes []byte) ([]PageText, error) {
	tmpIn := pdfPath
	if tmpIn == "" || !fileExists(tmpIn) || !isPDFFile(tmpIn) {
		f, err := os.CreateTemp("", "agentic-pdf-in-*.pdf")
		if err != nil {
			return nil, err
		}
		defer os.Remove(f.Name())
		if _, err := f.Write(pdfBytes); err != nil {
			f.Close()
			return nil, err
		}
		f.Close()
		tmpIn = f.Name()
	}
	htmlFile, err := os.CreateTemp("", "agentic-pdf-out-*.html")
	if err != nil {
		return nil, err
	}
	tmpOut := htmlFile.Name()
	htmlFile.Close()
	defer os.Remove(tmpOut)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, pdftotext, "-bbox-layout", tmpIn, tmpOut)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("pdftotext timed out after 60s")
		}
		return nil, fmt.Errorf("pdftotext: %s", strings.TrimSpace(stderr.String()))
	}

	raw, err := os.ReadFile(tmpOut)
	if err != nil {
		return nil, err
	}
	return parsePopplerBbox(raw)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func isPDFFile(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [5]byte
	n, _ := f.Read(hdr[:])
	return n >= 5 && bytes.Equal(hdr[:5], []byte("%PDF-"))
}

// parsePopplerBbox decodes pdftotext -bbox-layout XHTML using encoding/xml.
// Poppler emits <page width height><flow><block><line><word xMin yMin xMax yMax>
// with top-down Y coordinates; we normalize Y to bottom-up (pageHeight - yMin)
// so all downstream code shares a single coordinate convention.
func parsePopplerBbox(raw []byte) ([]PageText, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity

	var pages []PageText
	var curPage *PageText
	var curPageHeight float64
	var curLineWords []WordPos
	var inWord bool
	var curWord WordPos
	var wordText strings.Builder
	pageNo := 0

	flushLine := func() {
		if curPage == nil || len(curLineWords) == 0 {
			curLineWords = nil
			return
		}
		curPage.Words = append(curPage.Words, curLineWords...)
		for _, l := range joinWordsToLines(curLineWords) {
			if l != "" {
				curPage.Lines = append(curPage.Lines, l)
			}
		}
		curLineWords = nil
	}

	flushBlockBreak := func() {
		if curPage != nil && len(curPage.Lines) > 0 && curPage.Lines[len(curPage.Lines)-1] != "" {
			curPage.Lines = append(curPage.Lines, "")
		}
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			// If we already extracted pages before a trailing XML quirk, keep them.
			if len(pages) > 0 {
				break
			}
			return nil, fmt.Errorf("parsing poppler bbox XML: %w", err)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			switch strings.ToLower(t.Name.Local) {
			case "page":
				pageNo++
				curPageHeight = 792.0 // fallback Letter height if attribute absent
				for _, a := range t.Attr {
					if strings.EqualFold(a.Name.Local, "height") {
						if h, perr := strconv.ParseFloat(a.Value, 64); perr == nil && h > 0 {
							curPageHeight = h
						}
					}
				}
				pages = append(pages, PageText{Page: pageNo, Height: curPageHeight})
				curPage = &pages[len(pages)-1]
			case "line":
				curLineWords = nil
			case "word":
				inWord = true
				wordText.Reset()
				var xMin, yMin, xMax, yMax float64
				for _, a := range t.Attr {
					switch strings.ToLower(a.Name.Local) {
					case "xmin":
						xMin, _ = strconv.ParseFloat(a.Value, 64)
					case "ymin":
						yMin, _ = strconv.ParseFloat(a.Value, 64)
					case "xmax":
						xMax, _ = strconv.ParseFloat(a.Value, 64)
					case "ymax":
						yMax, _ = strconv.ParseFloat(a.Value, 64)
					}
				}
				h := yMax - yMin
				if h < 0 {
					h = 0
				}
				w := xMax - xMin
				if w < 0 {
					w = 0
				}
				// Convert top-down Poppler Y to bottom-up PDF Y so higher on page = larger Y.
				curWord = WordPos{
					X: xMin,
					Y: curPageHeight - yMin,
					W: w,
					H: h,
				}
			}

		case xml.CharData:
			if inWord {
				wordText.Write(t)
			}

		case xml.EndElement:
			switch strings.ToLower(t.Name.Local) {
			case "word":
				if inWord {
					s := strings.TrimSpace(wordText.String())
					if s != "" {
						curWord.S = s
						curLineWords = append(curLineWords, curWord)
					}
					inWord = false
				}
			case "line":
				flushLine()
			case "block", "flow":
				flushLine()
				flushBlockBreak()
			case "page":
				flushLine()
				// Trim trailing blank line on page.
				if curPage != nil {
					for len(curPage.Lines) > 0 && curPage.Lines[len(curPage.Lines)-1] == "" {
						curPage.Lines = curPage.Lines[:len(curPage.Lines)-1]
					}
				}
				curPage = nil
			}
		}
	}

	if len(pages) == 0 {
		return nil, fmt.Errorf("poppler produced no pages")
	}
	return pages, nil
}

// joinWordsToLines reconstructs ordered text lines from positioned words whose
// Y coordinates are bottom-up (larger Y = higher on the page).
func joinWordsToLines(words []WordPos) []string {
	sorted := make([]WordPos, len(words))
	copy(sorted, words)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Y != sorted[j].Y {
			return sorted[i].Y > sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})

	var out []string
	var cur []WordPos
	prevY := 0.0

	flushRow := func() {
		if len(cur) == 0 {
			return
		}
		row := make([]WordPos, len(cur))
		copy(row, cur)
		sort.SliceStable(row, func(i, j int) bool { return row[i].X < row[j].X })
		var b strings.Builder
		for k, w := range row {
			if k > 0 {
				gap := w.X - (row[k-1].X + row[k-1].W)
				if gap > 1.5 {
					b.WriteByte(' ')
				}
			}
			b.WriteString(w.S)
		}
		if s := strings.TrimSpace(b.String()); s != "" {
			out = append(out, s)
		}
		cur = nil
	}

	for _, w := range sorted {
		if len(cur) > 0 && prevY-w.Y > 2.5 {
			flushRow()
		}
		if len(cur) == 0 {
			prevY = w.Y
		}
		cur = append(cur, w)
	}
	flushRow()
	return out
}
