package core

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	SpecVersion = "1.2"
	AgentMD     = "agent.md"
	AgentHTML   = "agent.html"
	LLMSTxt     = "llms.txt"

	InfoKey      = "AgentReadability"
	InfoValue    = "agentic-pdf-spec/" + SpecVersion
	CanonicalKey = "CanonicalSource"

	XMPNamespace = "https://agenticpdf.org/ns/1.0/"
	XMPPrefix    = "agentic"

	SourceModeBornDigital = "born-digital"
	SourceModeExtracted   = "extracted"
	SourceModeAuthored    = "authored"
)

// MarkerKeywords are written to the PDF Keywords field so corpus-wide
// indexing can discover agentic files.
var MarkerKeywords = []string{"agent-readable", "agentic-pdf", "llm-readable"}

type Frontmatter struct {
	Title       string `yaml:"title"`
	Author      string `yaml:"author,omitempty"`
	Description string `yaml:"description"`
	DocVersion  string `yaml:"doc_version"`
	LastUpdated string `yaml:"last_updated"`
	Canonical   string `yaml:"canonical,omitempty"`
	SourcePages int    `yaml:"source_pages,omitempty"`
	SourceMode  string `yaml:"source_mode,omitempty"`
	Generator   string `yaml:"generator"`
}

func (fm Frontmatter) Render() string {
	data, err := yaml.Marshal(fm)
	if err != nil {
		// Should never happen for plain string/int fields; safe fallback.
		return fmt.Sprintf("---\ntitle: %q\ndescription: %q\ndoc_version: %q\nlast_updated: %q\ngenerator: %q\n---\n",
			fm.Title, fm.Description, fm.DocVersion, fm.LastUpdated, fm.Generator)
	}
	return "---\n" + string(data) + "---\n"
}

// SplitFrontmatter separates a leading YAML frontmatter block (without the
// surrounding --- fences) from the markdown body. Returns ok=false if no valid
// frontmatter block is present.
func SplitFrontmatter(md string) (yamlBlock string, body string, ok bool) {
	s := strings.ReplaceAll(md, "\r\n", "\n")
	if !strings.HasPrefix(s, "---\n") {
		return "", md, false
	}
	rest := s[4:]
	lines := strings.Split(rest, "\n")
	endIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return "", md, false
	}
	yamlBlock = strings.Join(lines[:endIdx], "\n")
	body = strings.Join(lines[endIdx+1:], "\n")
	body = strings.TrimPrefix(body, "\n")
	return yamlBlock, body, true
}

// ParseFrontmatter splits a leading YAML frontmatter block from the body and
// decodes its fields using a real YAML parser.
func ParseFrontmatter(md string) (map[string]string, string) {
	fm := map[string]string{}
	yamlBlock, body, ok := SplitFrontmatter(md)
	if !ok {
		return fm, md
	}
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(yamlBlock), &raw); err == nil {
		for k, v := range raw {
			if v == nil {
				continue
			}
			fm[k] = fmt.Sprint(v)
		}
		return fm, body
	}
	// Fallback for malformed YAML frontmatter in third-party files.
	for _, line := range strings.Split(yamlBlock, "\n") {
		k, v, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		fm[strings.TrimSpace(k)] = v
	}
	return fm, body
}

// DefaultSpoolDir is the TCC-safe folder where print jobs are dropped.
func DefaultSpoolDir() string {
	if runtime.GOOS == "darwin" {
		return "/Users/Shared/Agentic-Spool"
	}
	return filepath.Join(os.TempDir(), "agentic-spool")
}

// DefaultOutDir is the TCC-safe folder where finished agentic PDFs land.
func DefaultOutDir() string {
	if runtime.GOOS == "darwin" {
		return "/Users/Shared/Agentic-PDF"
	}
	return filepath.Join(os.TempDir(), "agentic-pdf")
}
