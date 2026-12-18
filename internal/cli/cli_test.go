package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/msanvido/agentic-pdf/internal/core"
)

func TestAgentifyReadCheckWorkflow(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join("..", "..", "docs", "demo", "acme-q2-results.pdf")
	out := filepath.Join(tmp, "acme.agent.pdf")

	// Agentify without --canonical MUST NOT leak local file:// paths.
	if err := Agentify(src, out, "", "", "", true); err != nil {
		t.Fatalf("Agentify: %v", err)
	}

	// Read default mode: must NOT include leading YAML frontmatter fence.
	var defBuf bytes.Buffer
	if err := ReadTo(&defBuf, out, false, false, false); err != nil {
		t.Fatalf("Read default: %v", err)
	}
	if strings.HasPrefix(defBuf.String(), "---\n") {
		t.Fatalf("default Read should strip frontmatter, got:\n%s", defBuf.String()[:80])
	}

	// Read --raw: MUST preserve leading YAML frontmatter fence and no file:// canonical.
	var rawBuf bytes.Buffer
	if err := ReadTo(&rawBuf, out, true, false, false); err != nil {
		t.Fatalf("Read --raw: %v", err)
	}
	if !strings.HasPrefix(rawBuf.String(), "---\n") {
		t.Fatalf("--raw must include frontmatter")
	}
	if strings.Contains(rawBuf.String(), "file://") {
		t.Fatalf("Agentify leaked local file:// path into agent.md:\n%s", rawBuf.String())
	}

	// Read --meta: MUST be a single valid JSON object.
	var metaBuf bytes.Buffer
	if err := ReadTo(&metaBuf, out, false, false, true); err != nil {
		t.Fatalf("Read --meta: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(metaBuf.Bytes(), &parsed); err != nil {
		t.Fatalf("Read --meta produced invalid JSON: %v\n%s", err, metaBuf.String())
	}
	if _, ok := parsed["frontmatter"]; !ok {
		t.Fatalf("Read --meta JSON missing frontmatter key: %v", parsed)
	}

	// Check --strict --json: must succeed and return valid JSON report.
	var chkBuf bytes.Buffer
	if err := CheckTo(&chkBuf, out, true, true); err != nil {
		t.Fatalf("Check --strict --json failed: %v\n%s", err, chkBuf.String())
	}
	var rep core.ValidationReport
	if err := json.Unmarshal(chkBuf.Bytes(), &rep); err != nil {
		t.Fatalf("Check --json invalid JSON: %v", err)
	}
	if !rep.Conforming || rep.Score < 95 {
		t.Fatalf("expected conforming score >=95, got %+v", rep)
	}

	// Check on plain non-agentic PDF must return ErrCheckFailed.
	var plainBuf bytes.Buffer
	err := CheckTo(&plainBuf, src, true, false)
	var checkErr ErrCheckFailed
	if !errors.As(err, &checkErr) {
		t.Fatalf("expected ErrCheckFailed on plain PDF, got %v", err)
	}
}

func TestPrintWithHTMLAndAttach(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join("..", "..", "docs", "demo", "acme-q2-results.pdf")
	out := filepath.Join(tmp, "custom.pdf")
	mdPath := filepath.Join(tmp, "my.md")
	htmlPath := filepath.Join(tmp, "my.html")
	extraPath := filepath.Join(tmp, "terms.txt")

	md := `---
title: "Custom Contract"
description: "Manually authored agentic layer for a commercial agreement with full terms and definitions."
doc_version: "1.0"
last_updated: "2026-08-23T00:00:00Z"
generator: "manual/1.0"
---

# Custom Contract

## Summary

Manually authored agentic layer for a commercial agreement with full terms and definitions.

## Content

Section 1: Payment terms are net 30.

## Sitemap

- agent.md

## Glossary

_None._
`
	html := `<!doctype html><html><head><meta name="description" content="Custom"><meta property="og:title" content="Custom Contract"></head><body><h1>Custom Contract</h1></body></html>`
	_ = os.WriteFile(mdPath, []byte(md), 0o644)
	_ = os.WriteFile(htmlPath, []byte(html), 0o644)
	_ = os.WriteFile(extraPath, []byte("terms body"), 0o644)

	if err := Print(src, out, mdPath, htmlPath, []string{extraPath}, "Custom Contract", "Legal", "https://example.org/contract.pdf"); err != nil {
		t.Fatalf("Print failed: %v", err)
	}

	data, _ := os.ReadFile(out)
	atts, err := core.ReadAttachments(data)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, a := range atts {
		names[a.Name] = true
	}
	if !names[core.AgentMD] || !names[core.AgentHTML] || !names["terms.txt"] {
		t.Fatalf("expected agent.md, agent.html, and terms.txt attached; got %v", names)
	}
}

func TestReceiveHandlerAndCollisionSafety(t *testing.T) {
	outDir := t.TempDir()
	h := NewReceiveHandler(outDir)

	// Health check.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("unexpected /health response: %d %q", rec.Code, rec.Body.String())
	}

	// Reject GET /print.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/print", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET /print, got %d", rec.Code)
	}

	// Reject non-PDF payload.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/print", strings.NewReader("not a pdf")))
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for non-PDF, got %d", rec.Code)
	}

	// POST valid PDF twice with a malicious traversal/injection title:
	// must sanitize filename AND not overwrite the first output!
	pdfBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "demo", "acme-q2-results.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/print", bytes.NewReader(pdfBytes))
		req.Header.Set("X-Job-Id", "42")
		req.Header.Set("X-Job-Title", `../../evil"$(id) report`)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /print #%d failed: %d %s", i+1, rec.Code, rec.Body.String())
		}
	}

	entries, _ := os.ReadDir(outDir)
	if len(entries) != 2 {
		t.Fatalf("expected 2 distinct output files (no overwrite), got %d", len(entries))
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "..") || strings.Contains(e.Name(), "/") {
			t.Fatalf("unsafe output filename created: %q", e.Name())
		}
	}
}

func TestConvertSpooledFileIdempotentAndCaseInsensitive(t *testing.T) {
	if !hasPDFExt("REPORT.PDF") || !hasPDFExt("report.pdf") || hasPDFExt("notes.txt") {
		t.Fatal("hasPDFExt case handling failed")
	}
	spoolDir := t.TempDir()
	outDir := t.TempDir()
	src, err := os.ReadFile(filepath.Join("..", "..", "docs", "demo", "acme-q2-results.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	drop := filepath.Join(spoolDir, "Q2.PDF")
	_ = os.WriteFile(drop, src, 0o644)

	if err := convertSpooledFile(drop, outDir); err != nil {
		t.Fatalf("convertSpooledFile: %v", err)
	}
	entries, _ := os.ReadDir(outDir)
	if len(entries) != 1 {
		t.Fatalf("expected 1 converted file, got %d", len(entries))
	}

	// Dropping the already-agentic PDF back into convertSpooledFile must skip it.
	outDir2 := t.TempDir()
	if err := convertSpooledFile(filepath.Join(outDir, entries[0].Name()), outDir2); err != nil {
		t.Fatalf("re-convert agentic file: %v", err)
	}
	entries2, _ := os.ReadDir(outDir2)
	if len(entries2) != 0 {
		t.Fatalf("expected already-agentic PDF to be skipped, got %d files", len(entries2))
	}
}
