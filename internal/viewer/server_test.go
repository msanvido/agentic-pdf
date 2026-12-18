package viewer

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/msanvido/agentic-pdf/internal/core"
)

func TestSpec7TransportAndContentNegotiation(t *testing.T) {
	rawPDF, err := os.ReadFile(filepath.Join("..", "..", "docs", "demo", "acme-q2-results.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	pages, err := core.ExtractPagesAuto("", rawPDF)
	if err != nil {
		t.Fatal(err)
	}
	agentPDF, err := core.InjectAgentLayer(rawPDF, pages, "", "", "", "https://example.org/acme.pdf", "1.0", true)
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(agentPDF)

	// 1. GET / without markdown Accept -> HTML viewer UI + Vary: Accept.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("GET / expected HTML viewer, got %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept") {
		t.Fatalf("GET / missing Vary: Accept header")
	}

	// 2. GET / with Accept: text/markdown -> raw agent.md + canonical Link header.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/markdown, text/html;q=0.8")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("content negotiation failed: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Link") != `</doc.pdf>; rel="canonical"` {
		t.Fatalf("unexpected Link header: %q", rec.Header().Get("Link"))
	}
	if !strings.Contains(rec.Body.String(), "# ACME Industries plc") {
		t.Fatalf("negotiated markdown missing expected title")
	}

	// 3. GET /agent.md -> raw markdown.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent.md", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("GET /agent.md failed: %d", rec.Code)
	}

	// 4. GET /agent.html -> HTML mirror.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent.html", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `property="og:title"`) {
		t.Fatalf("GET /agent.html failed: %d", rec.Code)
	}

	// 5. GET /doc.pdf -> visual PDF with canonical Link header.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/doc.pdf", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("GET /doc.pdf failed: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 6. Path traversal and nested paths rejected on /demo/.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demo/sub/secret.pdf", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for nested path, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demo/../../etc/passwd", nil))
	if rec.Code == http.StatusOK {
		t.Fatalf("expected non-200 for traversal, got %d", rec.Code)
	}

	// 7. Non-agentic PDF returns 404 on /agent.md and falls back to viewer on /.
	hPlain := NewHandler(rawPDF)
	rec = httptest.NewRecorder()
	hPlain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent.md", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on /agent.md for plain PDF, got %d", rec.Code)
	}
}
