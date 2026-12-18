package core

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

func init() {
	// Never try to create ~/.config/pdfcpu or ~/Library/Application Support/pdfcpu.
	// That panics in sandboxed, container, CI, or read-only-HOME environments.
	api.DisableConfigDir()
}

func defaultConf() *model.Configuration {
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	return conf
}

type embedSpec struct {
	Name           string
	Data           []byte
	MediaType      string // e.g. "text/markdown"
	Desc           string
	AFRelationship string // PDF 2.0 / PDF/A-3: "Alternative", "Supplement", "Data"
}

// InjectAgentLayer embeds the agentic layer into a PDF in a single context pass:
// agent.md (+ optional agent.html) attachments with MIME subtypes and PDF 2.0
// Associated Files (/AF + /AFRelationship), XMP metadata, Info markers, and
// Keywords. Unrelated existing attachments are preserved.
func InjectAgentLayer(pdfBytes []byte, pages []PageText, title, author, description, canonical, docVersion string, withHTML bool) ([]byte, error) {
	return InjectAgentLayerWithMode(pdfBytes, pages, title, author, description, canonical, docVersion, SourceModeExtracted, withHTML)
}

// InjectAgentLayerWithMode is like InjectAgentLayer with an explicit source_mode.
func InjectAgentLayerWithMode(pdfBytes []byte, pages []PageText, title, author, description, canonical, docVersion, sourceMode string, withHTML bool) ([]byte, error) {
	markdown, fm := BuildAgentMarkdownWithMode(pages, title, description, canonical, docVersion, author, sourceMode)

	specs := []embedSpec{
		{
			Name:           AgentMD,
			Data:           []byte(markdown),
			MediaType:      "text/markdown",
			Desc:           "Agentic PDF markdown mirror (" + InfoValue + ")",
			AFRelationship: "Alternative",
		},
	}
	if withHTML {
		html := RenderAgentHTML(markdown, fm)
		specs = append(specs, embedSpec{
			Name:           AgentHTML,
			Data:           []byte(html),
			MediaType:      "text/html",
			Desc:           "Agentic PDF HTML mirror (" + InfoValue + ")",
			AFRelationship: "Alternative",
		})
	}

	props := map[string]string{
		"Title":   fm.Title,
		"Subject": fm.Description,
		InfoKey:   InfoValue,
		"Creator": "agentic-pdf",
	}
	if fm.Author != "" {
		props["Author"] = fm.Author
	}
	if fm.Canonical != "" {
		props[CanonicalKey] = fm.Canonical
	}

	return applyLayerSinglePass(pdfBytes, specs, props, fm)
}

// InjectCustom embeds user-provided agent markdown, optional HTML, and any extra
// attachments without automatic extraction. Spec Info markers, Keywords, PDF 2.0
// /AF links, and XMP metadata are still set; unrelated existing attachments are
// preserved.
func InjectCustom(pdfBytes []byte, mdContent []byte, htmlContent []byte, attachPaths []string, title, author, canonical string) ([]byte, error) {
	var specs []embedSpec
	var fm Frontmatter
	fm.SourceMode = SourceModeAuthored
	fm.Generator = "agentic-pdf/" + SpecVersion

	if len(mdContent) > 0 {
		parsed, _ := ParseFrontmatter(string(mdContent))
		if title == "" {
			title = parsed["title"]
		}
		if author == "" {
			author = parsed["author"]
		}
		if canonical == "" {
			canonical = parsed["canonical"]
		}
		fm.Title = title
		fm.Author = author
		fm.Description = parsed["description"]
		fm.Canonical = canonical
		if parsed["source_mode"] != "" {
			fm.SourceMode = parsed["source_mode"]
		}
		specs = append(specs, embedSpec{
			Name:           AgentMD,
			Data:           mdContent,
			MediaType:      "text/markdown",
			Desc:           "Agentic PDF markdown mirror (" + InfoValue + ")",
			AFRelationship: "Alternative",
		})
	}
	if len(htmlContent) > 0 {
		specs = append(specs, embedSpec{
			Name:           AgentHTML,
			Data:           htmlContent,
			MediaType:      "text/html",
			Desc:           "Agentic PDF HTML mirror (" + InfoValue + ")",
			AFRelationship: "Alternative",
		})
	}
	for _, p := range attachPaths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("reading attachment %q: %w", p, err)
		}
		name := filepath.Base(p)
		mediaType := mediaTypeForName(name)
		rel := "Supplement"
		if name == AgentMD || name == AgentHTML {
			rel = "Alternative"
		}
		specs = append(specs, embedSpec{
			Name:           name,
			Data:           data,
			MediaType:      mediaType,
			Desc:           "Agentic PDF attachment",
			AFRelationship: rel,
		})
	}

	props := map[string]string{InfoKey: InfoValue}
	if title != "" {
		props["Title"] = title
		fm.Title = title
	}
	if fm.Description != "" {
		props["Subject"] = fm.Description
	}
	if author != "" {
		props["Author"] = author
		fm.Author = author
	}
	if canonical != "" {
		props[CanonicalKey] = canonical
		fm.Canonical = canonical
	}

	return applyLayerSinglePass(pdfBytes, specs, props, fm)
}

func mediaTypeForName(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown":
		return "text/markdown"
	case ".html", ".htm":
		return "text/html"
	case ".txt":
		return "text/plain"
	case ".json":
		return "application/json"
	case ".xml":
		return "application/xml"
	}
	if mt := mime.TypeByExtension(filepath.Ext(name)); mt != "" {
		if semi := strings.IndexByte(mt, ';'); semi >= 0 {
			mt = strings.TrimSpace(mt[:semi])
		}
		return mt
	}
	return "application/octet-stream"
}

// applyLayerSinglePass loads the PDF once, refreshes only the target/agent
// attachments (leaving unrelated user attachments intact), attaches specs with
// MIME subtypes and PDF 2.0 /AF entries, updates XMP metadata + Info dict +
// Keywords, and writes the PDF once.
func applyLayerSinglePass(pdfBytes []byte, specs []embedSpec, props map[string]string, fm Frontmatter) (out []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("pdf manipulation panicked: %v", p)
		}
	}()

	conf := defaultConf()
	ctx, err := api.ReadValidateAndOptimize(bytes.NewReader(pdfBytes), conf)
	if err != nil {
		return nil, fmt.Errorf("reading PDF: %w", err)
	}

	// Build set of attachment names to replace (always includes core agent files
	// so re-agentifying refreshes cleanly without removing unrelated user files).
	replaceSet := map[string]bool{
		AgentMD:   true,
		AgentHTML: true,
		LLMSTxt:   true,
	}
	for _, s := range specs {
		replaceSet[s.Name] = true
	}

	// Remove only existing agent/target attachments, preserving unrelated ones.
	if existing, lerr := ctx.ListAttachments(); lerr == nil && len(existing) > 0 {
		var toRemove []string
		for _, a := range existing {
			id := a.ID
			if id == "" {
				id = a.FileName
			}
			if replaceSet[id] || replaceSet[a.FileName] {
				toRemove = append(toRemove, id)
			}
		}
		if len(toRemove) > 0 {
			_, _ = removeAttachmentsSafe(ctx, toRemove)
		}
	}
	pruneCatalogAF(ctx, replaceSet)

	// Attach all requested files with MIME /Subtype, /AFRelationship, and /AF.
	now := time.Now().UTC()
	var afRefs []types.IndirectRef
	for _, s := range specs {
		ir, aerr := addAssociatedAttachment(ctx, s, now)
		if aerr != nil {
			return nil, fmt.Errorf("attaching %s: %w", s.Name, aerr)
		}
		afRefs = append(afRefs, *ir)
	}
	if len(afRefs) > 0 {
		appendCatalogAF(ctx, afRefs)
	}

	// Write XMP metadata packet into Catalog /Metadata.
	if err := writeXMPMetadata(ctx, fm); err != nil {
		return nil, fmt.Errorf("writing XMP metadata: %w", err)
	}

	// Keywords + Info dictionary properties on the same context.
	if err := pdfcpu.KeywordsAdd(ctx, MarkerKeywords); err != nil {
		return nil, fmt.Errorf("setting keywords: %w", err)
	}
	if err := pdfcpu.PropertiesAdd(ctx, props); err != nil {
		return nil, fmt.Errorf("setting properties: %w", err)
	}

	var buf bytes.Buffer
	if err := api.WriteContext(ctx, &buf); err != nil {
		return nil, fmt.Errorf("writing PDF: %w", err)
	}
	return buf.Bytes(), nil
}

func removeAttachmentsSafe(ctx *model.Context, ids []string) (removed bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("remove attachments panic: %v", p)
		}
	}()
	return ctx.RemoveAttachments(ids)
}

// addAssociatedAttachment adds an embedded file to /Names /EmbeddedFiles with
// explicit MIME /Subtype on the stream and /AFRelationship on the Filespec.
func addAssociatedAttachment(ctx *model.Context, s embedSpec, modTime time.Time) (*types.IndirectRef, error) {
	xRefTable := ctx.XRefTable
	if err := xRefTable.LocateNameTree("EmbeddedFiles", true); err != nil {
		return nil, fmt.Errorf("EmbeddedFiles name tree: locate: %w", err)
	}

	streamIR, err := xRefTable.NewEmbeddedStreamDict(bytes.NewReader(s.Data), modTime)
	if err != nil {
		return nil, fmt.Errorf("create embedded stream: %w", err)
	}
	if s.MediaType != "" {
		if sd, _, derr := xRefTable.DereferenceStreamDict(*streamIR); derr == nil && sd != nil {
			sd.InsertName("Subtype", s.MediaType)
		}
	}

	fsDict, err := xRefTable.NewFileSpecDict(s.Name, s.Name, s.Desc, *streamIR)
	if err != nil {
		return nil, fmt.Errorf("create file spec: %w", err)
	}
	if s.AFRelationship != "" {
		fsDict.InsertName("AFRelationship", s.AFRelationship)
	}

	fsIR, err := xRefTable.IndRefForNewObject(fsDict)
	if err != nil {
		return nil, fmt.Errorf("add file spec object: %w", err)
	}

	m := model.NameMap{s.Name: []types.Dict{fsDict}}
	if err := xRefTable.Names["EmbeddedFiles"].Add(xRefTable, s.Name, *fsIR, m, []string{"F", "UF"}); err != nil {
		return nil, fmt.Errorf("EmbeddedFiles name tree add: %w", err)
	}
	return fsIR, nil
}

// pruneCatalogAF removes stale Filespec references whose filename is in names
// from the Catalog /AF array while keeping unrelated Associated Files intact.
func pruneCatalogAF(ctx *model.Context, names map[string]bool) {
	root := ctx.RootDict
	if root == nil {
		return
	}
	afObj, found := root.Find("AF")
	if !found {
		return
	}
	arr, err := ctx.DereferenceArray(afObj)
	if err != nil || len(arr) == 0 {
		return
	}
	kept := make(types.Array, 0, len(arr))
	for _, item := range arr {
		d, derr := ctx.DereferenceDict(item)
		if derr != nil || d == nil {
			kept = append(kept, item)
			continue
		}
		fn := fileSpecName(d)
		if !names[fn] {
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		root.Delete("AF")
	} else {
		root.Update("AF", kept)
	}
}

func appendCatalogAF(ctx *model.Context, refs []types.IndirectRef) {
	root := ctx.RootDict
	if root == nil {
		return
	}
	var arr types.Array
	if afObj, found := root.Find("AF"); found {
		if existing, err := ctx.DereferenceArray(afObj); err == nil {
			arr = append(arr, existing...)
		}
	}
	for _, r := range refs {
		arr = append(arr, r)
	}
	root.Update("AF", arr)
}

func fileSpecName(d types.Dict) string {
	for _, k := range []string{"UF", "F"} {
		if s := d.StringEntry(k); s != nil && *s != "" {
			if decoded, err := types.StringLiteralToString(types.StringLiteral(*s)); err == nil {
				return decoded
			}
			return *s
		}
	}
	return ""
}

// buildXMPPacket builds a valid, self-contained XMP metadata packet declaring
// the Agentic PDF namespace alongside Dublin Core and PDF keywords.
func buildXMPPacket(fm Frontmatter) []byte {
	var b strings.Builder
	b.WriteString(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?>` + "\n")
	b.WriteString(`<x:xmpmeta xmlns:x="adobe:ns:meta/">` + "\n")
	b.WriteString(` <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">` + "\n")
	b.WriteString(`  <rdf:Description rdf:about=""`)
	b.WriteString(` xmlns:dc="http://purl.org/dc/elements/1.1/"`)
	b.WriteString(` xmlns:pdf="http://ns.adobe.com/pdf/1.3/"`)
	b.WriteString(` xmlns:xmp="http://ns.adobe.com/xap/1.0/"`)
	b.WriteString(` xmlns:` + XMPPrefix + `="` + XMPNamespace + `">` + "\n")

	fmt.Fprintf(&b, "   <%s:specVersion>%s</%s:specVersion>\n", XMPPrefix, xmlEscapeText(SpecVersion), XMPPrefix)
	fmt.Fprintf(&b, "   <%s:agentFile>%s</%s:agentFile>\n", XMPPrefix, xmlEscapeText(AgentMD), XMPPrefix)
	if fm.SourceMode != "" {
		fmt.Fprintf(&b, "   <%s:sourceMode>%s</%s:sourceMode>\n", XMPPrefix, xmlEscapeText(fm.SourceMode), XMPPrefix)
	}
	if fm.Canonical != "" {
		fmt.Fprintf(&b, "   <%s:canonicalSource>%s</%s:canonicalSource>\n", XMPPrefix, xmlEscapeText(fm.Canonical), XMPPrefix)
	}
	if fm.Title != "" {
		b.WriteString("   <dc:title><rdf:Alt><rdf:li xml:lang=\"x-default\">" + xmlEscapeText(fm.Title) + "</rdf:li></rdf:Alt></dc:title>\n")
	}
	if fm.Description != "" {
		b.WriteString("   <dc:description><rdf:Alt><rdf:li xml:lang=\"x-default\">" + xmlEscapeText(fm.Description) + "</rdf:li></rdf:Alt></dc:description>\n")
	}
	if fm.Author != "" {
		b.WriteString("   <dc:creator><rdf:Seq><rdf:li>" + xmlEscapeText(fm.Author) + "</rdf:li></rdf:Seq></dc:creator>\n")
	}
	fmt.Fprintf(&b, "   <pdf:Keywords>%s</pdf:Keywords>\n", xmlEscapeText(strings.Join(MarkerKeywords, ", ")))
	fmt.Fprintf(&b, "   <xmp:CreatorTool>%s</xmp:CreatorTool>\n", xmlEscapeText("agentic-pdf/"+SpecVersion))
	if fm.LastUpdated != "" {
		fmt.Fprintf(&b, "   <xmp:ModifyDate>%s</xmp:ModifyDate>\n", xmlEscapeText(fm.LastUpdated))
	}
	b.WriteString("  </rdf:Description>\n </rdf:RDF>\n</x:xmpmeta>\n")
	b.WriteString(`<?xpacket end="w"?>`)
	return []byte(b.String())
}

func xmlEscapeText(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func writeXMPMetadata(ctx *model.Context, fm Frontmatter) error {
	if ctx.RootDict == nil {
		return nil
	}
	packet := buildXMPPacket(fm)
	d := types.NewDict()
	d.InsertName("Type", "Metadata")
	d.InsertName("Subtype", "XML")
	streamLen := int64(len(packet))
	sd := types.StreamDict{
		Dict:         d,
		Content:      packet,
		Raw:          packet,
		StreamLength: &streamLen,
	}
	sd.InsertInt("Length", len(packet))
	ir, err := ctx.XRefTable.IndRefForNewObject(sd)
	if err != nil {
		return err
	}
	ctx.RootDict.Update("Metadata", *ir)
	return nil
}

func escapeAttr(s string) string {
	r := strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

type Attachment struct {
	Name string
	Data []byte
	Desc string
}

// AttachmentMeta describes an embedded file's PDF-level metadata (MIME subtype,
// /AFRelationship, and whether it is referenced in Catalog /AF).
type AttachmentMeta struct {
	Name           string
	MediaType      string
	AFRelationship string
	InCatalogAF    bool
}

// ReadAttachments returns all embedded files (name -> data).
func ReadAttachments(pdfBytes []byte) ([]Attachment, error) {
	conf := defaultConf()
	ctx, err := api.ReadContext(bytes.NewReader(pdfBytes), conf)
	if err != nil {
		return nil, err
	}
	if err := api.ValidateContext(ctx); err != nil {
		return nil, err
	}
	atts, err := ctx.ExtractAttachments(nil)
	if err != nil {
		// pdfcpu returns an error when a PDF simply has no EmbeddedFiles tree.
		if strings.Contains(err.Error(), "no attachments available") {
			return nil, nil
		}
		return nil, err
	}
	out := make([]Attachment, 0, len(atts))
	for _, a := range atts {
		if a.Reader == nil {
			continue
		}
		data, err := io.ReadAll(a.Reader)
		if err != nil {
			continue
		}
		name := a.FileName
		if name == "" {
			name = a.ID
		}
		if name == "" {
			name = fmt.Sprintf("attachment_%d", len(out)+1)
		}
		out = append(out, Attachment{Name: name, Data: data, Desc: a.Desc})
	}
	return out, nil
}

// ReadAttachmentMeta inspects PDF Catalog /AF entries and EmbeddedFiles
// Filespec/stream dictionaries for conformance validation.
func ReadAttachmentMeta(pdfBytes []byte) ([]AttachmentMeta, error) {
	conf := defaultConf()
	ctx, err := api.ReadContext(bytes.NewReader(pdfBytes), conf)
	if err != nil {
		return nil, err
	}
	if err := api.ValidateContext(ctx); err != nil {
		return nil, err
	}

	afSet := map[string]bool{}
	var metas []AttachmentMeta
	seen := map[string]int{}

	if ctx.RootDict != nil {
		if afObj, found := ctx.RootDict.Find("AF"); found {
			if arr, aerr := ctx.DereferenceArray(afObj); aerr == nil {
				for _, item := range arr {
					d, derr := ctx.DereferenceDict(item)
					if derr != nil || d == nil {
						continue
					}
					fn := fileSpecName(d)
					if fn == "" {
						continue
					}
					afSet[fn] = true
					m := AttachmentMeta{
						Name:           fn,
						MediaType:      extractFileSpecMediaType(ctx, d),
						AFRelationship: extractNameEntry(d, "AFRelationship"),
						InCatalogAF:    true,
					}
					seen[fn] = len(metas)
					metas = append(metas, m)
				}
			}
		}
	}

	// Also include any EmbeddedFiles not referenced by /AF.
	if atts, lerr := ctx.ListAttachments(); lerr == nil {
		for _, a := range atts {
			name := a.FileName
			if name == "" {
				name = a.ID
			}
			if _, ok := seen[name]; !ok {
				metas = append(metas, AttachmentMeta{
					Name:        name,
					InCatalogAF: afSet[name],
				})
			}
		}
	}
	return metas, nil
}

func extractNameEntry(d types.Dict, key string) string {
	if n := d.NameEntry(key); n != nil {
		return *n
	}
	return ""
}

func extractFileSpecMediaType(ctx *model.Context, fsDict types.Dict) string {
	efObj, found := fsDict.Find("EF")
	if !found {
		return ""
	}
	efDict, err := ctx.DereferenceDict(efObj)
	if err != nil || efDict == nil {
		return ""
	}
	for _, k := range []string{"UF", "F"} {
		refObj, ok := efDict.Find(k)
		if !ok {
			continue
		}
		sd, _, serr := ctx.DereferenceStreamDict(refObj)
		if serr != nil || sd == nil {
			continue
		}
		if sub := sd.NameEntry("Subtype"); sub != nil {
			return decodePDFName(*sub)
		}
	}
	return ""
}

// decodePDFName unescapes #XX hex sequences in PDF names (e.g. text#2fmarkdown -> text/markdown).
func decodePDFName(s string) string {
	if !strings.ContainsRune(s, '#') {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && i+2 < len(s) {
			var v byte
			if _, err := fmt.Sscanf(s[i+1:i+3], "%02x", &v); err == nil {
				b.WriteByte(v)
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ReadXMP returns the raw Catalog /Metadata XMP packet if present.
func ReadXMP(pdfBytes []byte) (string, error) {
	conf := defaultConf()
	ctx, err := api.ReadContext(bytes.NewReader(pdfBytes), conf)
	if err != nil {
		return "", err
	}
	if ctx.RootDict == nil {
		return "", nil
	}
	metaObj, found := ctx.RootDict.Find("Metadata")
	if !found {
		return "", nil
	}
	sd, _, err := ctx.DereferenceStreamDict(metaObj)
	if err != nil || sd == nil {
		return "", err
	}
	if err := sd.Decode(); err == nil && len(sd.Content) > 0 {
		return string(sd.Content), nil
	}
	return string(sd.Raw), nil
}

// Properties returns the document Info dictionary entries we care about.
func ReadProperties(pdfBytes []byte) (map[string]string, error) {
	conf := defaultConf()
	return api.Properties(bytes.NewReader(pdfBytes), conf)
}

// ReadKeywords returns the document's PDF Keywords list.
func ReadKeywords(pdfBytes []byte) ([]string, error) {
	conf := defaultConf()
	return api.Keywords(bytes.NewReader(pdfBytes), conf)
}

// PDFDocInfo is the subset of standard metadata we carry over.
type PDFDocInfo struct {
	Title    string
	Author   string
	Subject  string
	Keywords []string
}

// ReadPDFInfo returns the document's standard metadata (title, author, subject, keywords).
func ReadPDFInfo(pdfBytes []byte) (*PDFDocInfo, error) {
	conf := defaultConf()
	info, err := api.PDFInfo(bytes.NewReader(pdfBytes), "", nil, false, conf)
	if err != nil || info == nil {
		return nil, err
	}
	return &PDFDocInfo{
		Title:    info.Title,
		Author:   info.Author,
		Subject:  info.Subject,
		Keywords: info.Keywords,
	}, nil
}
