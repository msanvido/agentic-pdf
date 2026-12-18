package core

import (
	"strings"
	"testing"
)

func TestFrontmatterRoundTrip(t *testing.T) {
	orig := Frontmatter{
		Title:       `ACME: "Q2" Results — Café & Co.`,
		Author:      "Office of the CFO",
		Description: "Comprehensive quarterly financial results covering Platform, Services, and Hardware segments with YoY comparisons.",
		DocVersion:  "2.1",
		LastUpdated: "2026-08-23T12:00:00Z",
		Canonical:   "https://example.org/acme-q2.pdf",
		SourcePages: 4,
		SourceMode:  SourceModeBornDigital,
		Generator:   "agentic-pdf/" + SpecVersion,
	}

	rendered := orig.Render()
	doc := rendered + "\n# " + orig.Title + "\n\nBody text\n---\nHorizontal rule in body\n"

	parsed, body := ParseFrontmatter(doc)
	if parsed["title"] != orig.Title {
		t.Fatalf("title mismatch: got %q, want %q", parsed["title"], orig.Title)
	}
	if parsed["author"] != orig.Author {
		t.Fatalf("author mismatch: got %q, want %q", parsed["author"], orig.Author)
	}
	if parsed["description"] != orig.Description {
		t.Fatalf("description mismatch: got %q, want %q", parsed["description"], orig.Description)
	}
	if parsed["source_mode"] != SourceModeBornDigital {
		t.Fatalf("source_mode mismatch: got %q", parsed["source_mode"])
	}
	if !strings.Contains(body, "Horizontal rule in body") {
		t.Fatalf("body lost content after embedded ---: %q", body)
	}

	// Verify CRLF handling as well.
	crlfDoc := strings.ReplaceAll(doc, "\n", "\r\n")
	parsedCRLF, bodyCRLF := ParseFrontmatter(crlfDoc)
	if parsedCRLF["title"] != orig.Title || !strings.Contains(bodyCRLF, "Body text") {
		t.Fatalf("CRLF frontmatter parsing failed: %+v / %q", parsedCRLF, bodyCRLF)
	}
}

func TestParsePopplerBboxCoordinateOrderAndEntities(t *testing.T) {
	// Top-down Poppler XHTML: header at yMin=100, row1 at yMin=120, row2 at yMin=140.
	// Also tests entity unescaping: &amp;lt; must decode once to &lt;, not <.
	xmlInput := `<!DOCTYPE html>
<html><body><doc>
<page width="612.0" height="792.0">
  <flow>
    <block>
      <line><word xMin="50" yMin="60" xMax="250" yMax="82">Quarterly</word><word xMin="255" yMin="60" xMax="340" yMax="82">Report</word></line>
    </block>
    <block>
      <line><word xMin="50" yMin="100" xMax="120" yMax="111">Segment</word><word xMin="220" yMin="100" xMax="280" yMax="111">Revenue</word><word xMin="360" yMin="100" xMax="400" yMax="111">YoY</word></line>
      <line><word xMin="50" yMin="120" xMax="120" yMax="131">Platform</word><word xMin="220" yMin="120" xMax="260" yMax="131">11.2</word><word xMin="360" yMin="120" xMax="395" yMax="131">+15%</word></line>
      <line><word xMin="50" yMin="140" xMax="120" yMax="151">Hardware</word><word xMin="220" yMin="140" xMax="260" yMax="151">2.1</word><word xMin="360" yMin="140" xMax="395" yMax="151">-9%</word></line>
    </block>
    <block>
      <line><word xMin="50" yMin="200" xMax="180" yMax="211">R&amp;D</word><word xMin="185" yMin="200" xMax="240" yMax="211">&amp;lt;5%</word></line>
    </block>
  </flow>
</page>
</doc></body></html>`

	pages, err := parsePopplerBbox([]byte(xmlInput))
	if err != nil {
		t.Fatalf("parsePopplerBbox error: %v", err)
	}
	if len(pages) != 1 {
		t.Fatalf("expected 1 page, got %d", len(pages))
	}

	// Verify title detection picks the large 22pt heading on page 1.
	if got := GuessTitle(pages); got != "Quarterly Report" {
		t.Fatalf("GuessTitle = %q, want %q", got, "Quarterly Report")
	}

	// Verify entity unescaping happened exactly once.
	joined := strings.Join(pages[0].Lines, "\n")
	if !strings.Contains(joined, "R&D &lt;5%") {
		t.Fatalf("entity unescaping failed; got lines:\n%s", joined)
	}

	// Verify DetectTables produces rows in top-to-bottom order (Segment is header, NOT Hardware!).
	tables := DetectTables(pages)
	if len(tables) != 1 {
		t.Fatalf("expected 1 table, got %d", len(tables))
	}
	if tables[0].Header[0] != "Segment" || tables[0].Header[1] != "Revenue" {
		t.Fatalf("table header inverted or wrong: %v", tables[0].Header)
	}
	if len(tables[0].Rows) != 2 || tables[0].Rows[0][0] != "Platform" || tables[0].Rows[1][0] != "Hardware" {
		t.Fatalf("table rows wrong order: %v", tables[0].Rows)
	}
}

func TestDetectFiguresMultilineCaption(t *testing.T) {
	pages := []PageText{{
		Page: 2,
		Lines: []string{
			"Revenue mix",
			"Figure 1: Revenue mix by segment, Q2 FY2026. Platform remains the largest",
			"contributor at 61% of total revenue; Hardware continues its planned decline.",
			"",
			"Next paragraph.",
		},
	}}
	figs := DetectFigures(pages)
	if len(figs) != 1 {
		t.Fatalf("expected 1 figure, got %d", len(figs))
	}
	if !strings.Contains(figs[0].Title, "Hardware continues its planned decline.") {
		t.Fatalf("multi-line caption truncated: %q", figs[0].Title)
	}
}

func TestTextToMarkdownPreservesH2Skeleton(t *testing.T) {
	pages := []PageText{{
		Page: 1,
		Lines: []string{
			"EXECUTIVE SUMMARY",
			"Revenue grew strongly across all enterprise segments during the quarter.",
			"",
			"S",
			"ﬁ",
			"RISK FACTORS",
			"Supply chain disruptions may impact delivery timelines.",
		},
	}}
	md := TextToMarkdown(pages)
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(line, "## ") {
			t.Fatalf("TextToMarkdown must not emit H2 headings inside ## Content, found: %q", line)
		}
	}
	if !strings.Contains(md, "#### Executive Summary _(p.1)_") {
		t.Fatalf("expected H4 heading for EXECUTIVE SUMMARY, got:\n%s", md)
	}
	if strings.Contains(md, "#### S ") || strings.Contains(md, "#### Fi ") {
		t.Fatalf("single-char noise should not become headings:\n%s", md)
	}
}

func TestRenderTablesEscapesPipesAndNewlines(t *testing.T) {
	ts := renderTables([]Table{{
		Page:   1,
		Header: []string{"Metric", "A | B"},
		Rows:   [][]string{{"Growth\nRate", "10% | 12%"}},
	}})
	if !strings.Contains(ts, `A \| B`) || !strings.Contains(ts, `10% \| 12%`) {
		t.Fatalf("pipes were not escaped:\n%s", ts)
	}
	if strings.Contains(ts, "Growth\nRate") {
		t.Fatalf("newlines inside cells were not collapsed:\n%s", ts)
	}
}

func TestMarkdownToHTMLAndRenderAgentHTML(t *testing.T) {
	fm := Frontmatter{
		Title:       `Q2 <Results> & "Outlook"`,
		Description: "Detailed quarterly results and forward-looking operational metrics for all divisions.",
		DocVersion:  "1.0",
		LastUpdated: "2026-08-23T00:00:00Z",
		Canonical:   "https://example.org/q2.pdf",
		Generator:   "agentic-pdf/1.2",
	}
	md := fm.Render() + `
# Q2 <Results> & "Outlook"

> Important **note** & context.

| Col A | Col B |
| --- | --- |
| 1 | 2 |

Check [safe](https://example.org) and [bad](javascript:alert(1)).
`
	html := RenderAgentHTML(md, fm)
	if strings.Contains(html, "doc_version:") {
		t.Fatalf("frontmatter leaked into rendered HTML:\n%s", html)
	}
	if strings.Contains(html, "&amp;amp;") {
		t.Fatalf("double HTML escaping detected:\n%s", html)
	}
	if !strings.Contains(html, "<table>") || !strings.Contains(html, "<blockquote>") {
		t.Fatalf("expected table and blockquote in HTML:\n%s", html)
	}
	if strings.Contains(html, "javascript:") {
		t.Fatalf("unsafe javascript: link survived into HTML:\n%s", html)
	}
	if !strings.Contains(html, `property="og:title"`) || !strings.Contains(html, `rel="canonical"`) {
		t.Fatalf("missing OpenGraph or canonical tags in agent.html:\n%s", html)
	}
}

func TestScannedPDFWarningInSummary(t *testing.T) {
	pages := []PageText{{Page: 1, Lines: nil}, {Page: 2, Lines: nil}}
	if !IsLikelyScanned(pages) {
		t.Fatal("expected empty pages to be detected as likely scanned")
	}
	md, fm := BuildAgentMarkdown(pages, "Scanned Contract", "", "", "", "")
	if len(fm.Description) < 50 {
		t.Fatalf("description must be >= 50 chars even on scanned docs, got %d", len(fm.Description))
	}
	if !strings.Contains(md, "scanned images") {
		t.Fatalf("expected scanned-document note in ## Summary:\n%s", md)
	}
}
