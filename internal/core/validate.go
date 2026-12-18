package core

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// CheckResult is a single conformance or quality check outcome.
type CheckResult struct {
	ID     string `json:"id"`
	Level  string `json:"level"` // "MUST", "SHOULD", "MAY"
	Weight int    `json:"weight"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// ValidationReport summarizes spec conformance and quality scoring for a PDF.
type ValidationReport struct {
	Conforming      bool          `json:"conforming"`
	Score           int           `json:"score"`
	Rating          string        `json:"rating"`
	SpecVersion     string        `json:"spec_version,omitempty"`
	Title           string        `json:"title,omitempty"`
	Author          string        `json:"author,omitempty"`
	LastUpdated     string        `json:"last_updated,omitempty"`
	SourceMode      string        `json:"source_mode,omitempty"`
	HasMD           bool          `json:"has_agent_md"`
	HasHTML         bool          `json:"has_agent_html"`
	HasLLMS         bool          `json:"has_llms_txt"`
	HasAF           bool          `json:"has_associated_files"`
	HasXMP          bool          `json:"has_xmp_metadata"`
	FidelityOverlap float64       `json:"fidelity_overlap"` // 0..1, or -1 if visual text unavailable
	Checks          []CheckResult `json:"checks"`
	Warnings        []string      `json:"warnings,omitempty"`
}

var (
	specMarkerRE = regexp.MustCompile(`^agentic-pdf-spec/(\d+\.\d+)$`)
	xmpSpecVerRE = regexp.MustCompile(`<agentic:specVersion>\s*([^<\s]+)\s*</agentic:specVersion>`)
	pageRefRE    = regexp.MustCompile(`_\(p\.\d+\)_`)
)

// Validate evaluates a PDF against the Agentic PDF specification (v1.2) and
// computes conformance (all MUST items) plus a 0–100 quality score.
func Validate(pdfBytes []byte) (*ValidationReport, error) {
	atts, err := ReadAttachments(pdfBytes)
	if err != nil {
		return nil, fmt.Errorf("reading attachments: %w", err)
	}
	attMeta, _ := ReadAttachmentMeta(pdfBytes)
	props, _ := ReadProperties(pdfBytes)
	keywords, _ := ReadKeywords(pdfBytes)
	xmp, _ := ReadXMP(pdfBytes)

	rep := &ValidationReport{
		FidelityOverlap: -1,
	}

	var mdBytes, htmlBytes []byte
	for _, a := range atts {
		switch a.Name {
		case AgentMD:
			rep.HasMD = true
			mdBytes = a.Data
		case AgentHTML:
			rep.HasHTML = true
			htmlBytes = a.Data
		case LLMSTxt:
			rep.HasLLMS = true
		}
	}

	var mdMeta *AttachmentMeta
	for i := range attMeta {
		if attMeta[i].Name == AgentMD {
			mdMeta = &attMeta[i]
			rep.HasAF = attMeta[i].InCatalogAF
			break
		}
	}
	rep.HasXMP = strings.Contains(xmp, XMPNamespace)

	// 1. MUST: agent.md present, non-empty, valid UTF-8.
	mdOK := rep.HasMD && len(strings.TrimSpace(string(mdBytes))) > 0 && utf8.Valid(mdBytes)
	mdDetail := "agent.md present and valid UTF-8"
	if !rep.HasMD {
		mdDetail = "agent.md attachment is missing"
	} else if len(strings.TrimSpace(string(mdBytes))) == 0 {
		mdDetail = "agent.md attachment is empty"
	} else if !utf8.Valid(mdBytes) {
		mdDetail = "agent.md is not valid UTF-8"
	}
	rep.Checks = append(rep.Checks, CheckResult{
		ID: "agent_md_present", Level: "MUST", Weight: 25, Passed: mdOK, Detail: mdDetail,
	})

	mdStr := string(mdBytes)
	fm, body := ParseFrontmatter(mdStr)
	rep.Title = fm["title"]
	if rep.Title == "" {
		rep.Title = props["Title"]
	}
	rep.Author = fm["author"]
	if rep.Author == "" {
		rep.Author = props["Author"]
	}
	rep.LastUpdated = fm["last_updated"]
	rep.SourceMode = fm["source_mode"]

	// 2. MUST: required frontmatter fields + description >= 50 chars + valid ISO-8601 timestamp.
	fmOK, fmDetail := validateFrontmatter(mdStr, fm)
	rep.Checks = append(rep.Checks, CheckResult{
		ID: "frontmatter_required", Level: "MUST", Weight: 20, Passed: fmOK, Detail: fmDetail,
	})

	// 3. MUST: H1 matching title + required H2 skeleton in order.
	skelOK, skelDetail := validateSkeleton(body, fm["title"])
	rep.Checks = append(rep.Checks, CheckResult{
		ID: "section_skeleton", Level: "MUST", Weight: 20, Passed: skelOK, Detail: skelDetail,
	})

	// 4. MUST: valid AgentReadability Info key (or XMP specVersion).
	infoVal := props[InfoKey]
	markerOK := false
	markerDetail := "AgentReadability Info key missing or invalid"
	if m := specMarkerRE.FindStringSubmatch(infoVal); m != nil {
		markerOK = true
		rep.SpecVersion = m[1]
		markerDetail = "AgentReadability=" + infoVal
	} else if xm := xmpSpecVerRE.FindStringSubmatch(xmp); xm != nil && rep.HasXMP {
		markerOK = true
		rep.SpecVersion = xm[1]
		markerDetail = "XMP agentic:specVersion=" + xm[1]
	}
	rep.Checks = append(rep.Checks, CheckResult{
		ID: "agent_readability_marker", Level: "MUST", Weight: 10, Passed: markerOK, Detail: markerDetail,
	})

	// 5. SHOULD: PDF 2.0 / PDF/A-3 Associated Files (/AF, /AFRelationship, MIME text/markdown).
	afOK := mdMeta != nil && mdMeta.InCatalogAF &&
		strings.EqualFold(mdMeta.MediaType, "text/markdown") &&
		mdMeta.AFRelationship != ""
	afDetail := "Catalog /AF, /AFRelationship, and text/markdown subtype present"
	if !afOK {
		afDetail = "missing PDF 2.0 /AF link, /AFRelationship, or text/markdown MIME subtype on agent.md"
	}
	rep.Checks = append(rep.Checks, CheckResult{
		ID: "associated_files_af", Level: "SHOULD", Weight: 7, Passed: afOK, Detail: afDetail,
	})

	// 6. SHOULD: XMP metadata stream with agentic namespace.
	xmpOK := rep.HasXMP && xmpSpecVerRE.MatchString(xmp)
	xmpDetail := "XMP metadata packet includes agentic namespace"
	if !xmpOK {
		xmpDetail = "XMP /Metadata stream missing agentic namespace"
	}
	rep.Checks = append(rep.Checks, CheckResult{
		ID: "xmp_metadata", Level: "SHOULD", Weight: 6, Passed: xmpOK, Detail: xmpDetail,
	})

	// 7. SHOULD: agent.html mirror with meta description + OpenGraph tags.
	htmlStr := string(htmlBytes)
	htmlLower := strings.ToLower(htmlStr)
	htmlOK := rep.HasHTML && len(strings.TrimSpace(htmlStr)) > 0 &&
		strings.Contains(htmlLower, `name="description"`) &&
		strings.Contains(htmlLower, `property="og:title"`)
	htmlDetail := "agent.html present with description and OpenGraph metadata"
	if !rep.HasHTML {
		htmlDetail = "agent.html attachment not present"
	} else if !htmlOK {
		htmlDetail = "agent.html missing <meta name=\"description\"> or og:title tags"
	}
	rep.Checks = append(rep.Checks, CheckResult{
		ID: "agent_html_mirror", Level: "SHOULD", Weight: 5, Passed: htmlOK, Detail: htmlDetail,
	})

	// 8. SHOULD: canonical source declared (warn on local file:// leaks).
	canon := fm["canonical"]
	if canon == "" {
		canon = props[CanonicalKey]
	}
	canonOK := canon != ""
	canonDetail := "canonical source declared"
	if !canonOK {
		canonDetail = "canonical source not declared (frontmatter canonical / Info CanonicalSource)"
	} else if strings.HasPrefix(strings.ToLower(canon), "file://") {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("canonical URI exposes a local filesystem path (%s)", canon))
	}
	rep.Checks = append(rep.Checks, CheckResult{
		ID: "canonical_source", Level: "SHOULD", Weight: 4, Passed: canonOK, Detail: canonDetail,
	})

	// 9. SHOULD: PDF Keywords contains agent-readable.
	kwOK := false
	for _, kw := range keywords {
		for _, tok := range strings.FieldsFunc(kw, func(r rune) bool { return r == ',' || r == ';' || unicode.IsSpace(r) }) {
			if strings.EqualFold(strings.TrimSpace(tok), "agent-readable") {
				kwOK = true
				break
			}
		}
	}
	kwDetail := "agent-readable keyword present"
	if !kwOK {
		kwDetail = "PDF Keywords missing agent-readable marker"
	}
	rep.Checks = append(rep.Checks, CheckResult{
		ID: "keywords_marker", Level: "SHOULD", Weight: 3, Passed: kwOK, Detail: kwDetail,
	})

	// 10. Optional structural checks for ## Tables and ## Figures if present.
	validateOptionalSections(body, rep)

	// 11. Visual-vs-mirror fidelity check (anti-drift / anti-spoofing signal).
	if mdOK {
		if pages, perr := ExtractPagesAuto("", pdfBytes); perr == nil && len(pages) > 0 {
			overlap, visualTokens := computeFidelityOverlap(pages, body)
			if visualTokens >= 15 {
				rep.FidelityOverlap = math.Round(overlap*1000) / 1000
				if overlap < 0.40 {
					rep.Warnings = append(rep.Warnings,
						fmt.Sprintf("low visual-to-mirror text overlap (%.0f%%) — verify agent.md accurately mirrors the visual pages", overlap*100))
				}
			}
		}
	}

	// Compute conformance (all MUST checks) and weighted score.
	conforming := true
	earned, total := 0, 0
	for _, c := range rep.Checks {
		total += c.Weight
		if c.Passed {
			earned += c.Weight
		} else if c.Level == "MUST" {
			conforming = false
		}
	}
	rep.Conforming = conforming
	if !mdOK || total == 0 {
		rep.Score = 0
	} else {
		rep.Score = int(math.Round(float64(earned) * 100 / float64(total)))
	}
	rep.Rating = scoreRating(rep.Score)
	return rep, nil
}

func scoreRating(score int) string {
	switch {
	case score >= 90:
		return "excellent"
	case score >= 70:
		return "good"
	case score >= 50:
		return "fair"
	default:
		return "needs work"
	}
}

func validateFrontmatter(md string, fm map[string]string) (bool, string) {
	if _, _, ok := SplitFrontmatter(md); !ok {
		return false, "missing leading YAML frontmatter block"
	}
	var missing []string
	for _, k := range []string{"title", "description", "doc_version", "last_updated", "generator"} {
		if strings.TrimSpace(fm[k]) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return false, "missing required frontmatter fields: " + strings.Join(missing, ", ")
	}
	if len([]rune(strings.TrimSpace(fm["description"]))) < 50 {
		return false, fmt.Sprintf("frontmatter description is too short (%d chars; minimum 50)", len([]rune(strings.TrimSpace(fm["description"]))))
	}
	if !isISO8601(fm["last_updated"]) {
		return false, fmt.Sprintf("frontmatter last_updated %q is not a valid ISO-8601 timestamp", fm["last_updated"])
	}
	return true, "all required frontmatter fields valid"
}

func isISO8601(s string) bool {
	s = strings.TrimSpace(s)
	layouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05Z",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if _, err := time.Parse(layout, s); err == nil {
			return true
		}
	}
	return false
}

func validateSkeleton(body, expectedTitle string) (bool, string) {
	if strings.TrimSpace(body) == "" {
		return false, "markdown body is empty"
	}
	var h1s []string
	var h2s []string
	inCode := false
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") {
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		if strings.HasPrefix(line, "# ") {
			h1s = append(h1s, strings.TrimSpace(strings.TrimPrefix(line, "# ")))
		} else if strings.HasPrefix(line, "## ") {
			h2s = append(h2s, strings.TrimSpace(strings.TrimPrefix(line, "## ")))
		}
	}
	if len(h1s) != 1 {
		return false, fmt.Sprintf("expected exactly 1 H1 heading, found %d", len(h1s))
	}
	if expectedTitle != "" && h1s[0] != strings.TrimSpace(expectedTitle) {
		return false, fmt.Sprintf("H1 %q does not match frontmatter title %q", h1s[0], expectedTitle)
	}

	required := []string{"Summary", "Content", "Sitemap", "Glossary"}
	pos := 0
	for _, h := range h2s {
		if pos < len(required) && h == required[pos] {
			pos++
		}
	}
	if pos < len(required) {
		return false, fmt.Sprintf("missing or out-of-order required H2 section %q (found H2s: %v)", required[pos], h2s)
	}
	return true, "H1 and required H2 skeleton (Summary, Content, Sitemap, Glossary) present in order"
}

func validateOptionalSections(body string, rep *ValidationReport) {
	sections := splitH2Sections(body)
	if tblSec, ok := sections["Tables"]; ok {
		hasTable := false
		for _, line := range strings.Split(tblSec, "\n") {
			if isTableSepRow(line) {
				hasTable = true
				break
			}
		}
		if !hasTable {
			rep.Warnings = append(rep.Warnings, "## Tables section present but contains no valid GFM markdown table")
		}
	}
	if figSec, ok := sections["Figures"]; ok {
		if !pageRefRE.MatchString(figSec) {
			rep.Warnings = append(rep.Warnings, "## Figures section present but missing page provenance references _(p.N)_")
		}
	}
}

func splitH2Sections(body string) map[string]string {
	res := map[string]string{}
	cur := ""
	var buf []string
	inCode := false
	flush := func() {
		if cur != "" {
			res[cur] = strings.Join(buf, "\n")
		}
		buf = nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
		}
		if !inCode && strings.HasPrefix(trimmed, "## ") {
			flush()
			cur = strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			continue
		}
		buf = append(buf, line)
	}
	flush()
	return res
}

// computeFidelityOverlap measures what fraction of unique significant visual
// tokens (len >= 3) appear in the markdown mirror body.
func computeFidelityOverlap(pages []PageText, mdBody string) (overlap float64, visualCount int) {
	visual := map[string]bool{}
	for _, pg := range pages {
		for _, line := range pg.Lines {
			for _, tok := range significantTokens(ligatureFixer.Replace(line)) {
				visual[tok] = true
			}
		}
	}
	if len(visual) == 0 {
		return 0, 0
	}
	mirror := map[string]bool{}
	for _, tok := range significantTokens(ligatureFixer.Replace(mdBody)) {
		mirror[tok] = true
	}
	matched := 0
	for tok := range visual {
		if mirror[tok] {
			matched++
		}
	}
	return float64(matched) / float64(len(visual)), len(visual)
}

func significantTokens(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) >= 3 {
			out = append(out, strings.ToLower(string(cur)))
		}
		cur = cur[:0]
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}
