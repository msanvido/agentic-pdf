package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/msanvido/agentic-pdf/internal/core"
)

// ErrCheckFailed signals that a check/validation failed (exit code 1 without
// printing an extra "error:" wrapper).
type ErrCheckFailed struct {
	Reason string
}

func (e ErrCheckFailed) Error() string { return e.Reason }

// Agentify automatically extracts everything from the source document
// (text, tables, figures, metadata) using the best available extraction
// tools, and embeds the generated agent layer.
func Agentify(input, output, title, author, canonical string, withHTML bool) error {
	if output == "" {
		ext := filepath.Ext(input)
		output = input[:len(input)-len(ext)] + ".agentic.pdf"
	}
	fmt.Fprintf(os.Stderr, "⏳ agentifying %s → %s\n", input, output)

	pdfBytes, err := core.ToPdf(input)
	if err != nil {
		return err
	}

	// Carry over the original PDF's own metadata where the command didn't
	// provide anything: an existing Info-dict Title beats a text-based guess.
	var existingAuthor string
	if info, ierr := core.ReadPDFInfo(pdfBytes); ierr == nil && info != nil {
		if title == "" {
			title = info.Title
		}
		existingAuthor = info.Author
	}
	if author == "" {
		author = existingAuthor
	}

	// Never auto-embed local file:// paths as canonical URIs (privacy/PII leak).
	// Callers opt in explicitly with --canonical.
	pages, err := core.ExtractPagesAuto(input, pdfBytes)
	if err != nil {
		return err
	}
	result, err := core.InjectAgentLayer(pdfBytes, pages, title, author, "", canonical, "", withHTML)
	if err != nil {
		return err
	}
	if err := os.WriteFile(output, result, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "✅ wrote %s (%d page(s), agentic layer embedded)\n", output, len(pages))
	return nil
}

// Print embeds user-provided agent markdown, optional HTML, and extra
// attachments into a PDF manually — no automatic extraction.
func Print(input, output, mdFile, htmlFile string, attaches []string, title, author, canonical string) error {
	if output == "" {
		ext := filepath.Ext(input)
		output = input[:len(input)-len(ext)] + ".print.pdf"
	}
	if mdFile == "" && htmlFile == "" && len(attaches) == 0 {
		return fmt.Errorf("print: nothing to embed — pass --md <file.md> (or --html/--attach); " +
			"did you mean 'agentify', which extracts the layer automatically?")
	}
	fmt.Fprintf(os.Stderr, "⏳ printing %s → %s\n", input, output)

	pdfBytes, err := core.ToPdf(input)
	if err != nil {
		return err
	}

	var mdContent, htmlContent []byte
	if mdFile != "" {
		mdContent, err = os.ReadFile(mdFile)
		if err != nil {
			return err
		}
	}
	if htmlFile != "" {
		htmlContent, err = os.ReadFile(htmlFile)
		if err != nil {
			return err
		}
	}

	result, err := core.InjectCustom(pdfBytes, mdContent, htmlContent, attaches, title, author, canonical)
	if err != nil {
		return err
	}
	if err := os.WriteFile(output, result, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "✅ wrote %s (custom agent layer embedded)\n", output)
	return nil
}

// Read prints the agent layer in the requested format to stdout.
func Read(input string, raw, htmlMode, meta bool) error {
	return ReadTo(os.Stdout, input, raw, htmlMode, meta)
}

// ReadTo writes the requested view of the agent layer to w.
func ReadTo(w io.Writer, input string, raw, htmlMode, meta bool) error {
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	atts, err := core.ReadAttachments(data)
	if err != nil {
		return fmt.Errorf("reading attachments: %w", err)
	}
	var md, html []byte
	for _, a := range atts {
		switch a.Name {
		case core.AgentMD:
			md = a.Data
		case core.AgentHTML:
			html = a.Data
		}
	}
	if md == nil && html == nil {
		return fmt.Errorf("no agentic layer found in %s — is this an agentic-pdf document?", input)
	}

	switch {
	case meta:
		props, _ := core.ReadProperties(data)
		keywords, _ := core.ReadKeywords(data)
		fm, _ := core.ParseFrontmatter(string(md))
		payload := map[string]any{
			"info":        props,
			"keywords":    keywords,
			"frontmatter": fm,
		}
		b, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, string(b))
		return err
	case raw:
		_, err = w.Write(md)
		return err
	case htmlMode:
		if html != nil {
			_, err = w.Write(html)
			return err
		}
		_, err = io.WriteString(w, core.MarkdownToHTML(string(md)))
		return err
	default:
		_, body := core.ParseFrontmatter(string(md))
		_, err = io.WriteString(w, body)
		return err
	}
}

// Check validates a PDF against the Agentic PDF specification and reports
// conformance and quality score.
func Check(input string, strict, jsonOut bool) error {
	return CheckTo(os.Stdout, input, strict, jsonOut)
}

// CheckTo writes the validation report to w. Returns ErrCheckFailed if no
// agent.md layer exists, or (when strict=true) if any MUST requirement fails.
func CheckTo(w io.Writer, input string, strict, jsonOut bool) error {
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	rep, err := core.Validate(data)
	if err != nil {
		return err
	}

	if jsonOut {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(w, string(b))
	} else if !rep.HasMD {
		fmt.Fprintf(w, "%s: no agentic layer (agent.md missing)\n", input)
	} else {
		status := "conforming"
		if !rep.Conforming {
			status = "non-conforming"
		}
		fmt.Fprintf(w, "%s: agentic layer present (%s · score %d/100 · %s)\n",
			input, status, rep.Score, rep.Rating)
		fmt.Fprintf(w, "  spec:       %s\n", orUnknown(rep.SpecVersion))
		fmt.Fprintf(w, "  title:      %s\n", orUnknown(rep.Title))
		if rep.Author != "" {
			fmt.Fprintf(w, "  author:     %s\n", rep.Author)
		}
		if rep.SourceMode != "" {
			fmt.Fprintf(w, "  mode:       %s\n", rep.SourceMode)
		}
		fmt.Fprintf(w, "  updated:    %s\n", orUnknown(rep.LastUpdated))
		fmt.Fprintf(w, "  agent.md:   %s\n", yesNo(rep.HasMD))
		fmt.Fprintf(w, "  agent.html: %s\n", yesNo(rep.HasHTML))
		fmt.Fprintf(w, "  llms.txt:   %s\n", yesNo(rep.HasLLMS))
		fmt.Fprintf(w, "  PDF/AF:     %s\n", yesNo(rep.HasAF))
		fmt.Fprintf(w, "  XMP:        %s\n", yesNo(rep.HasXMP))
		if rep.FidelityOverlap >= 0 {
			fmt.Fprintf(w, "  fidelity:   %.0f%% visual token overlap\n", rep.FidelityOverlap*100)
		}
		for _, c := range rep.Checks {
			if !c.Passed {
				fmt.Fprintf(w, "  ✗ [%s] %s: %s\n", c.Level, c.ID, c.Detail)
			}
		}
		for _, warn := range rep.Warnings {
			fmt.Fprintf(w, "  ⚠ %s\n", warn)
		}
	}

	if !rep.HasMD {
		return ErrCheckFailed{Reason: "no agentic layer"}
	}
	if strict && !rep.Conforming {
		return ErrCheckFailed{Reason: "document does not conform to all MUST requirements"}
	}
	return nil
}

// DebugTables prints detected tables for a PDF (development aid).
func DebugTables(input string) error {
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	pages, err := core.ExtractPagesAuto(input, data)
	if err != nil {
		return err
	}
	for i, pg := range pages {
		fmt.Printf("page %d: %d words, %d lines\n", pg.Page, len(pg.Words), len(pg.Lines))
		if i > 1 && pg.Page > 3 {
			break
		}
	}
	tables := core.DetectTables(pages)
	fmt.Printf("detected %d table(s)\n", len(tables))
	for _, t := range tables {
		fmt.Printf("- p%d caption=%q header=%v rows=%d\n", t.Page, t.Caption, t.Header, len(t.Rows))
	}
	return nil
}

func orUnknown(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// uniqueOutputPath returns dir/stem+suffix unless it already exists, in which
// case it appends " (2)", " (3)", ... so previous prints are never overwritten.
func uniqueOutputPath(dir, stem, suffix string) string {
	candidate := filepath.Join(dir, stem+suffix)
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return candidate
	}
	for n := 2; n < 10000; n++ {
		c := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, n, suffix))
		if _, err := os.Stat(c); os.IsNotExist(err) {
			return c
		}
	}
	return candidate
}

func hasPDFExt(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".pdf")
}
