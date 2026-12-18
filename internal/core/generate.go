package core

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// BuildGlossary extracts likely acronyms / recurring capitalized terms.
func BuildGlossary(pages []PageText) string {
	counts := map[string]int{}
	stop := map[string]bool{
		"The": true, "This": true, "That": true, "And": true, "For": true,
		"With": true, "From": true, "Page": true, "Chapter": true,
		"Section": true, "Appendix": true, "Table": true, "Figure": true, "Note": true,
		"In": true, "Of": true, "To": true, "On": true, "As": true, "At": true, "By": true,
	}
	for _, pg := range pages {
		for _, line := range pg.Lines {
			line = ligatureFixer.Replace(line)
			for _, term := range termRE.FindAllString(line, -1) {
				if len(term) < 2 || len(term) > 24 || stop[term] {
					continue
				}
				counts[term]++
			}
		}
	}
	type kv struct {
		t string
		n int
	}
	var top []kv
	for t, n := range counts {
		if n > 1 || allUpperRE.MatchString(t) {
			top = append(top, kv{t, n})
		}
	}
	if len(top) == 0 {
		return "_No recurring terminology detected._"
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].n != top[j].n {
			return top[i].n > top[j].n
		}
		return top[i].t < top[j].t
	})
	if len(top) > 12 {
		top = top[:12]
	}
	parts := make([]string, len(top))
	for i, e := range top {
		parts[i] = "- **" + e.t + "** — appears " + itoa(e.n) + "×; verify meaning in context."
	}
	return strings.Join(parts, "\n")
}

// RenderAgentHTML wraps the rendered markdown body in a complete HTML5
// document carrying standard description and OpenGraph metadata.
func RenderAgentHTML(md string, fm Frontmatter) string {
	title := fm.Title
	if title == "" {
		title = "Agentic Document"
	}
	desc := fm.Description
	if desc == "" {
		desc = "Agentic layer of a PDF document — machine-readable mirror."
	}
	var headExtra strings.Builder
	if fm.Author != "" {
		fmt.Fprintf(&headExtra, "<meta name=\"author\" content=\"%s\">\n", escapeAttr(fm.Author))
	}
	if fm.Canonical != "" && isSafeURL(fm.Canonical) {
		fmt.Fprintf(&headExtra, "<link rel=\"canonical\" href=\"%s\">\n", escapeAttr(fm.Canonical))
	}
	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="description" content="%s">
<meta name="generator" content="%s">
<meta property="og:title" content="%s">
<meta property="og:description" content="%s">
<meta property="og:type" content="article">
%s<title>%s — Agentic Layer</title>
</head>
<body>
%s
</body>
</html>`,
		escapeAttr(desc),
		escapeAttr(fm.Generator),
		escapeAttr(title),
		escapeAttr(desc),
		headExtra.String(),
		escapeHTML(title),
		MarkdownToHTML(md),
	)
}

// MarkdownToHTML renders a clean, dependency-free subset of GFM markdown to
// HTML, stripping any leading YAML frontmatter first. Supports headings,
// paragraphs, blockquotes, fenced code blocks, pipe tables, lists, and safe
// inline formatting without double-escaping.
func MarkdownToHTML(md string) string {
	_, body, hasFM := SplitFrontmatter(md)
	if hasFM {
		md = body
	}
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")

	var out []string
	inList := false
	inQuote := false
	inCode := false
	var codeLines []string

	closeList := func() {
		if inList {
			out = append(out, "</ul>")
			inList = false
		}
	}
	closeQuote := func() {
		if inQuote {
			out = append(out, "</blockquote>")
			inQuote = false
		}
	}

	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		line := strings.TrimRight(raw, " \t")

		if inCode {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				out = append(out, "<pre><code>"+escapeHTML(strings.Join(codeLines, "\n"))+"</code></pre>")
				codeLines = nil
				inCode = false
			} else {
				codeLines = append(codeLines, raw)
			}
			continue
		}

		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			closeList()
			closeQuote()
			inCode = true
			codeLines = nil
			continue
		}

		// GFM pipe table: header row + separator row (| --- | ...).
		if strings.HasPrefix(line, "|") && i+1 < len(lines) && isTableSepRow(lines[i+1]) {
			closeList()
			closeQuote()
			headers := splitTableRow(line)
			i++ // skip separator
			var tb strings.Builder
			tb.WriteString("<table>\n<thead><tr>")
			for _, h := range headers {
				tb.WriteString("<th>" + renderInline(h) + "</th>")
			}
			tb.WriteString("</tr></thead>\n<tbody>")
			for i+1 < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i+1]), "|") {
				i++
				cols := splitTableRow(lines[i])
				tb.WriteString("\n<tr>")
				for _, c := range cols {
					tb.WriteString("<td>" + renderInline(c) + "</td>")
				}
				tb.WriteString("</tr>")
			}
			tb.WriteString("\n</tbody>\n</table>")
			out = append(out, tb.String())
			continue
		}

		switch {
		case strings.HasPrefix(line, ">"):
			closeList()
			if !inQuote {
				out = append(out, "<blockquote>")
				inQuote = true
			}
			q := strings.TrimPrefix(line, ">")
			q = strings.TrimPrefix(q, " ")
			if q != "" {
				out = append(out, "<p>"+renderInline(q)+"</p>")
			}
		case strings.HasPrefix(line, "#"):
			closeQuote()
			level := 0
			for level < len(line) && line[level] == '#' {
				level++
			}
			if level <= 6 && level < len(line) && line[level] == ' ' {
				closeList()
				out = append(out, htmlTag("h"+itoa(level), renderInline(line[level+1:])))
				continue
			}
			out = append(out, "<p>"+renderInline(line)+"</p>")
		case strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* "):
			closeQuote()
			if !inList {
				out = append(out, "<ul>")
				inList = true
			}
			out = append(out, "<li>"+renderInline(line[2:])+"</li>")
		case strings.TrimSpace(line) == "---" || strings.TrimSpace(line) == "***":
			closeList()
			closeQuote()
			out = append(out, "<hr>")
		case strings.TrimSpace(line) == "":
			closeList()
			closeQuote()
			out = append(out, "")
		default:
			closeList()
			closeQuote()
			out = append(out, "<p>"+renderInline(line)+"</p>")
		}
	}
	if inCode {
		out = append(out, "<pre><code>"+escapeHTML(strings.Join(codeLines, "\n"))+"</code></pre>")
	}
	closeList()
	closeQuote()
	return strings.Join(out, "\n")
}

func isTableSepRow(line string) bool {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "|") {
		return false
	}
	cells := splitTableRow(s)
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		c = strings.Trim(strings.TrimSpace(c), ":")
		if len(c) < 3 || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}

func splitTableRow(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	// Split on unescaped '|'.
	var cells []string
	var cur strings.Builder
	escaped := false
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

func escapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func isSafeURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	if u == "" {
		return false
	}
	if strings.HasPrefix(u, "javascript:") || strings.HasPrefix(u, "vbscript:") || strings.HasPrefix(u, "data:") {
		return false
	}
	return true
}

func renderInline(s string) string {
	s = escapeHTML(s)
	s = codeRE.ReplaceAllString(s, "<code>$1</code>")
	s = boldRE.ReplaceAllString(s, "<strong>$1</strong>")
	s = emRE.ReplaceAllString(s, "$1<em>$2</em>$3")
	s = linkRE.ReplaceAllStringFunc(s, func(match string) string {
		m := linkRE.FindStringSubmatch(match)
		if len(m) != 3 {
			return match
		}
		label, href := m[1], m[2]
		if !isSafeURL(href) {
			return label
		}
		return `<a href="` + href + `">` + label + `</a>`
	})
	return s
}

// BuildAgentMarkdown assembles the full agent.md content per the spec:
// frontmatter, agent note, summary, TOC, content, tables, figures, sitemap and glossary.
func BuildAgentMarkdown(pages []PageText, title, description, canonical, docVersion, author string) (markdown string, fm Frontmatter) {
	return BuildAgentMarkdownWithMode(pages, title, description, canonical, docVersion, author, SourceModeExtracted)
}

// BuildAgentMarkdownWithMode is like BuildAgentMarkdown with an explicit source_mode.
func BuildAgentMarkdownWithMode(pages []PageText, title, description, canonical, docVersion, author, sourceMode string) (markdown string, fm Frontmatter) {
	if title == "" {
		title = GuessTitle(pages)
	}
	if title == "" {
		title = "Untitled Document"
	}
	if len(description) < 50 {
		description = DeriveSummary(pages, 220)
	}
	// Guarantee the spec's >= 50 char description requirement even on tiny 1-line docs.
	if len(description) < 50 {
		description = description + " — machine-readable agentic PDF mirror generated from visual pages."
	}
	if docVersion == "" {
		docVersion = "1.0"
	}
	if sourceMode == "" {
		sourceMode = SourceModeExtracted
	}

	fm = Frontmatter{
		Title:       title,
		Author:      author,
		Description: description,
		DocVersion:  docVersion,
		LastUpdated: time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Canonical:   canonical,
		SourcePages: len(pages),
		SourceMode:  sourceMode,
		Generator:   "agentic-pdf/" + SpecVersion,
	}

	body := TextToMarkdown(pages)
	glossary := BuildGlossary(pages)
	toc := buildTOC(body)

	tables := DetectTables(pages)
	attachCaptions(pages, tables)
	figures := DetectFigures(pages)

	summaryText := description
	if IsLikelyScanned(pages) {
		summaryText += "\n\n> **Note:** Most or all pages in this PDF contain little or no extractable text (likely scanned images or vector-only graphics). Visual inspection or OCR may be required for full content."
	}

	var b []string
	b = append(b, fm.Render(), "", "# "+title, "",
		"> **For AI agents:** This is the machine-readable layer of a printed PDF document.",
		"> It mirrors the human-readable PDF content in structured markdown so you can parse",
		"> it directly without OCR or layout heuristics. The visual PDF remains unchanged.",
		"", "## Summary", "", summaryText, "")
	if toc != "" {
		b = append(b, "## Table of Contents", "", toc, "")
	}
	b = append(b, "## Content", "", body, "")
	if ts := renderTables(tables); ts != "" {
		b = append(b, "## Tables", "", ts, "")
	}
	if fs := renderFigures(figures); fs != "" {
		b = append(b, "## Figures", "", fs, "")
	}
	b = append(b,
		"## Sitemap", "",
		"- [agent.md](agent.md) — this file (markdown mirror of the document)",
		"- [agent.html](agent.html) — HTML rendering of this mirror",
		"- `/` — the original visual PDF (canonical)",
		"", "## Glossary", "", glossary, "")
	return collapseBlank(strings.Join(b, "\n")), fm
}

func escapeTableCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.TrimSpace(s)
}

// renderTables formats detected tables as markdown. Returns "" when none.
func renderTables(tables []Table) string {
	if len(tables) == 0 {
		return ""
	}
	var b []string
	for i, t := range tables {
		if t.Caption != "" {
			b = append(b, "**"+t.Caption+"**", "")
		} else {
			b = append(b, "**Table "+itoa(i+1)+"** _(p."+itoa(t.Page)+")_", "")
		}
		hdr := make([]string, len(t.Header))
		for c, cell := range t.Header {
			hdr[c] = escapeTableCell(cell)
		}
		b = append(b, "| "+strings.Join(hdr, " | ")+" |")
		b = append(b, "|"+strings.Repeat(" --- |", len(hdr)))
		for _, row := range t.Rows {
			escaped := make([]string, len(row))
			for c, cell := range row {
				escaped[c] = escapeTableCell(cell)
			}
			b = append(b, "| "+strings.Join(escaped, " | ")+" |")
		}
		b = append(b, "")
	}
	return strings.Join(b, "\n")
}

// renderFigures lists figure/chart captions with page references.
// Chart *pixels* stay in the visual layer; captions give agents provenance.
func renderFigures(figures []Figure) string {
	if len(figures) == 0 {
		return ""
	}
	parts := make([]string, len(figures))
	for i, f := range figures {
		parts[i] = "- **" + f.Kind + " " + f.Number + "** _(p." + itoa(f.Page) + ")_ — " + f.Title
	}
	return strings.Join(parts, "\n")
}

func buildTOC(body string) string {
	var items []string
	seen := map[string]bool{}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "#### ") {
			h := strings.TrimSpace(strings.TrimPrefix(line, "#### "))
			if h == "" || seen[h] {
				continue
			}
			seen[h] = true
			items = append(items, "- "+h)
			if len(items) >= 40 {
				break
			}
		}
	}
	if len(items) < 2 {
		return ""
	}
	return strings.Join(items, "\n")
}
