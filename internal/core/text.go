package core

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/ledongthuc/pdf"
)

type WordPos struct {
	S    string  // text fragment
	X, Y float64 // position in points (X left→right, Y bottom→top)
	W    float64 // rendered width
	H    float64 // rendered height / font size in points (0 if unknown)
}

type PageText struct {
	Page   int
	Height float64   // page height in points (0 if unknown)
	Lines  []string
	Words  []WordPos // positioned fragments, for table/figure/title detection
}

// ExtractPages pulls per-page text out of a PDF. The ledongthuc/pdf reader
// preserves line structure and word coordinates, which our heuristics rely on.
func ExtractPages(pdfBytes []byte) ([]PageText, error) {
	rd := bytes.NewReader(pdfBytes)
	reader, err := pdf.NewReader(rd, int64(len(pdfBytes)))
	if err != nil {
		return nil, fmt.Errorf("opening PDF: %w", err)
	}
	var pages []PageText
	for i := 1; i <= reader.NumPage(); i++ {
		page := reader.Page(i)
		txt, err := page.GetPlainText(nil)
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", i, err)
		}
		pt := PageText{Page: i}
		for _, line := range strings.Split(txt, "\n") {
			line = strings.Join(strings.Fields(line), " ")
			if line != "" {
				pt.Lines = append(pt.Lines, line)
			} else if len(pt.Lines) > 0 && pt.Lines[len(pt.Lines)-1] != "" {
				pt.Lines = append(pt.Lines, "")
			}
		}
		pt.Words = positionedWords(page)
		for _, w := range pt.Words {
			if w.Y+w.H > pt.Height {
				pt.Height = w.Y + w.H
			}
		}
		pages = append(pages, pt)
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("no pages found")
	}
	return pages, nil
}

// positionedWords safely extracts positioned text fragments from a page.
func positionedWords(page pdf.Page) (words []WordPos) {
	defer func() { _ = recover() }() // Content() panics on malformed pages
	for _, t := range page.Content().Text {
		s := strings.TrimSpace(t.S)
		if s == "" {
			continue
		}
		words = append(words, WordPos{S: s, X: t.X, Y: t.Y, W: t.W, H: t.FontSize})
	}
	return words
}

var (
	bulletRE       = regexp.MustCompile(`^([-*•·‣◦]|\d+[.)])\s+`)
	sectionHintRE  = regexp.MustCompile(`(?i)^(chapter|section|appendix|part)\b`)
	dateQuarterRE  = regexp.MustCompile(`^(19|20)\d\d[:\-–—]`)
	ligatureFixer  = strings.NewReplacer("ﬁ", "fi", "ﬂ", "fl", "ﬀ", "ff", "ﬃ", "ffi", "ﬄ", "ffl")
)

const headingMaxLen = 80

// IsLikelyScanned reports whether a document appears to contain mostly
// non-extractable (scanned/image-only) pages.
func IsLikelyScanned(pages []PageText) bool {
	if len(pages) == 0 {
		return true
	}
	totalChars := 0
	for _, pg := range pages {
		for _, l := range pg.Lines {
			totalChars += len(strings.TrimSpace(l))
		}
	}
	return totalChars/len(pages) < 20
}

// TextToMarkdown converts extracted page text into structured markdown.
// Headings inside ## Content strictly use ### / #### so they never collide
// with the top-level H2 section skeleton required by the specification.
func TextToMarkdown(pages []PageText) string {
	var out []string
	var para []string
	flush := func() {
		if len(para) > 0 {
			out = append(out, strings.Join(para, " "), "")
			para = nil
		}
	}

	for _, pg := range pages {
		out = append(out, fmt.Sprintf("### Page %d", pg.Page), "")
		for i, rawLine := range pg.Lines {
			line := ligatureFixer.Replace(rawLine)
			if line == "" {
				flush()
				if len(out) > 0 && out[len(out)-1] != "" {
					out = append(out, "")
				}
				continue
			}
			prev, next := "", ""
			if i > 0 {
				prev = pg.Lines[i-1]
			}
			if i+1 < len(pg.Lines) {
				next = pg.Lines[i+1]
			}

			if bulletRE.MatchString(line) {
				flush()
				out = append(out, "- "+bulletRE.ReplaceAllString(line, ""))
				if !bulletRE.MatchString(next) {
					out = append(out, "")
				}
				continue
			}

			letterCount := countLetters(line)
			allUpper := letterCount >= 4 && line == strings.ToUpper(line)
			runes := []rune(line)
			first := runes[0]
			last := runes[len(runes)-1]
			startsUpperOrDigit := unicode.IsUpper(first) || unicode.IsDigit(first)
			isHeadingish := len(runes) >= 3 && len(runes) <= headingMaxLen &&
				letterCount >= 3 &&
				startsUpperOrDigit &&
				!dateQuarterRE.MatchString(line) &&
				!strings.ContainsRune(".,;:?!", last) &&
				!strings.Contains(line, ". ") &&
				(i == 0 || prev == "" || next == "" || allUpper)

			switch {
			case isHeadingish && allUpper:
				flush()
				out = append(out, "#### "+TitleCase(line)+fmt.Sprintf(" _(p.%d)_", pg.Page), "")
			case isHeadingish && (prev == "" && next == "") && !unicode.IsDigit(last):
				flush()
				out = append(out, "#### "+line+fmt.Sprintf(" _(p.%d)_", pg.Page), "")
			default:
				para = append(para, line)
				if strings.HasSuffix(line, ".") && (next == "" || bulletRE.MatchString(next)) {
					flush()
				}
			}
		}
		flush()
	}
	return collapseBlank(strings.Join(out, "\n"))
}

func countLetters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

func collapseBlank(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}

func TitleCase(s string) string {
	words := strings.Fields(strings.ToLower(s))
	for i, w := range words {
		r := []rune(w)
		if len(r) > 0 {
			r[0] = unicode.ToUpper(r[0])
			words[i] = string(r)
		}
	}
	return strings.Join(words, " ")
}

// DeriveSummary builds a description from the first content lines.
func DeriveSummary(pages []PageText, maxChars int) string {
	var b strings.Builder
outer:
	for _, pg := range pages {
		for _, line := range pg.Lines {
			line = strings.TrimSpace(ligatureFixer.Replace(line))
			if line == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteString(" ")
			}
			b.WriteString(line)
			if b.Len() >= maxChars {
				break outer
			}
		}
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		return "No extractable text was found in this document; pages appear to be scanned images or vector graphics."
	}
	if len(text) <= maxChars {
		return text
	}
	runes := []rune(text)
	if len(runes) <= maxChars {
		return text
	}
	cut := string(runes[:maxChars-1])
	if idx := strings.LastIndex(cut, " "); idx > 0 {
		cut = cut[:idx]
	}
	return cut + "…"
}

// GuessTitle infers a document title, preferring the largest-font line near the
// top of page 1 (visual prominence) over raw PDF content-stream order.
func GuessTitle(pages []PageText) string {
	if len(pages) == 0 {
		return ""
	}
	if title := guessTitleFromWords(pages[0]); title != "" {
		return title
	}
	for _, pg := range pages {
		limit := 8
		if len(pg.Lines) < limit {
			limit = len(pg.Lines)
		}
		for _, line := range pg.Lines[:limit] {
			line = strings.TrimSpace(ligatureFixer.Replace(line))
			if len(line) >= 3 && len(line) <= headingMaxLen &&
				countLetters(line) >= 3 && !sectionHintRE.MatchString(line) {
				if line == strings.ToUpper(line) {
					return TitleCase(line)
				}
				return line
			}
		}
	}
	return ""
}

// guessTitleFromWords groups page 1 words into visual rows and selects the
// largest-font row in the upper half of the page.
func guessTitleFromWords(pg PageText) string {
	if len(pg.Words) == 0 {
		return ""
	}
	var maxH float64
	for _, w := range pg.Words {
		if w.H > maxH {
			maxH = w.H
		}
	}
	if maxH <= 0 {
		return ""
	}

	rows := groupRowsByY(pg.Words)
	type candidate struct {
		text string
		avgH float64
		y    float64
	}
	var cands []candidate
	for _, row := range rows {
		sort.SliceStable(row, func(i, j int) bool { return row[i].X < row[j].X })
		var sumH float64
		for _, w := range row {
			sumH += w.H
		}
		avgH := sumH / float64(len(row))
		if avgH < maxH*0.85 {
			continue
		}
		// Only consider upper 55% of page if height is known.
		if pg.Height > 0 && row[0].Y < pg.Height*0.45 {
			continue
		}
		text := strings.TrimSpace(ligatureFixer.Replace(joinSegWords(row)))
		if len(text) < 3 || len(text) > headingMaxLen || countLetters(text) < 3 {
			continue
		}
		if sectionHintRE.MatchString(text) {
			continue
		}
		cands = append(cands, candidate{text: text, avgH: avgH, y: row[0].Y})
	}
	if len(cands) == 0 {
		return ""
	}
	// Prefer highest average height; break ties by highest Y (topmost on page).
	sort.SliceStable(cands, func(i, j int) bool {
		if abs(cands[i].avgH-cands[j].avgH) > 1.0 {
			return cands[i].avgH > cands[j].avgH
		}
		return cands[i].y > cands[j].y
	})
	best := cands[0].text
	if best == strings.ToUpper(best) {
		return TitleCase(best)
	}
	return best
}

// ToPdf converts arbitrary printable input to PDF bytes. Already-PDF input is
// passed through; anything else goes through the platform's cups filter chain.
func ToPdf(inputPath string) ([]byte, error) {
	data, err := os.ReadFile(inputPath)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(inputPath))
	if ext == ".pdf" || bytes.HasPrefix(data, []byte("%PDF-")) {
		return data, nil
	}
	return cupsFilterToPDF(inputPath)
}

func cupsFilterToPDF(inputPath string) ([]byte, error) {
	candidates := []string{"/usr/sbin/cupsfilter", "/usr/lib/cups/server/cupsfilter", "cupsfilter"}
	var bin string
	for _, c := range candidates {
		if filepath.IsAbs(c) {
			if _, err := os.Stat(c); err == nil {
				bin = c
				break
			}
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		return nil, fmt.Errorf("cupsfilter not found: cannot convert %q to PDF; provide a PDF instead", inputPath)
	}
	// Never hang forever: cupsfilter can deadlock when invoked from within a
	// CUPS backend while cupsd is busy with our own job.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-o", "media=A4", "-o", "fit-to-page", inputPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("converting %q timed out after 60s", inputPath)
	}
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return nil, fmt.Errorf("cupsfilter could not convert %q: %s", inputPath, detail)
	}
	if !bytes.HasPrefix(out, []byte("%PDF-")) {
		return nil, fmt.Errorf("cupsfilter produced no PDF for %q", inputPath)
	}
	return out, nil
}
