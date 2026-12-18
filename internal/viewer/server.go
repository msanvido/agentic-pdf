package viewer

import (
	"embed"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/msanvido/agentic-pdf/internal/core"
)

//go:embed viewer.html
var indexHTML []byte

//go:embed demo/*.agent.pdf
var demoFiles embed.FS

// NewHandler builds the HTTP handler for a given PDF, implementing SPEC §7
// transport and content negotiation:
//   - GET /doc.pdf       → visual PDF with Link: </doc.pdf>; rel="canonical"
//   - GET /agent.md      → raw markdown mirror (text/markdown; charset=utf-8)
//   - GET /agent.html    → HTML rendering of the mirror
//   - GET / + Accept: text/markdown → raw markdown mirror (content negotiation)
//   - GET /              → interactive split-pane HTML viewer
func NewHandler(data []byte) http.Handler {
	var agentMD, agentHTML []byte
	if atts, err := core.ReadAttachments(data); err == nil {
		for _, a := range atts {
			switch a.Name {
			case core.AgentMD:
				agentMD = a.Data
			case core.AgentHTML:
				agentHTML = a.Data
			}
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Add("Vary", "Accept")
		if wantsMarkdown(r.Header.Get("Accept")) && len(agentMD) > 0 {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			w.Header().Set("Link", `</doc.pdf>; rel="canonical"`)
			_, _ = w.Write(agentMD)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("/doc.pdf", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Link", `</doc.pdf>; rel="canonical"`)
		_, _ = w.Write(data)
	})
	mux.HandleFunc("/agent.md", func(w http.ResponseWriter, r *http.Request) {
		if len(agentMD) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Link", `</doc.pdf>; rel="canonical"`)
		_, _ = w.Write(agentMD)
	})
	mux.HandleFunc("/agent.html", func(w http.ResponseWriter, r *http.Request) {
		if len(agentHTML) == 0 && len(agentMD) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Link", `</doc.pdf>; rel="canonical"`)
		if len(agentHTML) > 0 {
			_, _ = w.Write(agentHTML)
			return
		}
		_, _ = w.Write([]byte(core.MarkdownToHTML(string(agentMD))))
	})
	mux.HandleFunc("/demo/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/demo/")
		if name != filepath.Base(name) || !strings.HasSuffix(name, ".pdf") {
			http.NotFound(w, r)
			return
		}
		pdf, err := demoFiles.ReadFile("demo/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(pdf)
	})
	return mux
}

func wantsMarkdown(accept string) bool {
	for _, part := range strings.Split(accept, ",") {
		media := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if strings.EqualFold(media, "text/markdown") || strings.EqualFold(media, "text/x-markdown") {
			return true
		}
	}
	return false
}

// Serve hosts a local viewer for the given PDF.
// The UI is fully client-side: pdf.js renders the pages and extracts the
// embedded agent layer in the browser; the server also exposes SPEC §7 endpoints.
func Serve(pdfPath string, port int, openBrowser bool) error {
	pdfPath, err := filepath.Abs(pdfPath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(pdfPath)
	if err != nil {
		return err
	}

	mux := NewHandler(data)

	addr := fmt.Sprintf("http://localhost:%d/", port)
	hasLayer := hasAgentLayer(data)
	fmt.Printf("👁  viewing %s\n", pdfPath)
	fmt.Printf("   viewer:   %s\n", addr)
	if hasLayer {
		fmt.Printf("   markdown: %sagent.md\n", addr)
		fmt.Println("   agentic layer detected ✔")
	} else {
		fmt.Fprintln(os.Stderr, "   ⚠ no agentic layer in this PDF (showing visual content only)")
	}
	fmt.Println("   Ctrl-C to stop")

	server := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", port), Handler: mux}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		<-sig
		_ = server.Close()
		os.Exit(0)
	}()

	if openBrowser {
		openURL(addr + "?file=doc.pdf")
	}
	return server.ListenAndServe()
}

func openURL(url string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", url).Start()
	case "windows":
		_ = exec.Command("cmd", "/c", "start", url).Start()
	default:
		_ = exec.Command("xdg-open", url).Start()
	}
}

func hasAgentLayer(pdfBytes []byte) bool {
	atts, err := core.ReadAttachments(pdfBytes)
	if err != nil {
		return false
	}
	for _, a := range atts {
		if a.Name == core.AgentMD || a.Name == core.AgentHTML {
			return true
		}
	}
	return false
}
