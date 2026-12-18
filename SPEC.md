# Agentic PDF Specification

**Version 1.2** · Status: stable · Maintained in
[msanvido/agentic-pdf](https://github.com/msanvido/agentic-pdf) ·
License: [CC-BY-4.0](https://creativecommons.org/licenses/by/4.0/) (specification) / MIT (reference implementation)

An open specification for embedding a hidden, machine-readable layer inside
ordinary PDF documents so that AI agents can read them without OCR or layout
heuristics — while human readers see exactly the same pages they always did.

The key words **MUST**, **MUST NOT**, **SHOULD**, **SHOULD NOT**, and **MAY**
are to be interpreted as described in RFC 2119.

---

## 1. Abstract

An *agentic PDF* is a conforming PDF document that carries its content a
second time: as structured markdown (and optionally HTML) stored in standard
PDF EmbeddedFiles attachments and linked via PDF 2.0 / PDF/A-3 Associated Files
(`/AF`). Nothing changes visually. Agents extract one attachment and receive
the full document — frontmatter metadata, headings, tables, figure captions —
as plain text.

The design goal: *born-digital* documents should not need to be re-parsed by
OCR engines or vision models on every consumption. The producing tool knows
the content already; this spec defines how to ship it alongside the pixels.

## 2. Terminology

- **Visual layer** — the PDF pages as rendered for humans.
- **Agent layer** — the set of embedded files defined by this spec.
- **Mirror** — an agent-layer file whose content represents the visual
  layer's information.
- **Generator** — any tool that produces agentic PDFs. The reference CLI
  provides `agentic-pdf agentify` (automatic extraction) and
  `agentic-pdf print` (embedding a manually authored or born-digital layer).

## 3. Layer composition & PDF 2.0 / PDF/A-3 alignment

| Attachment   | Requirement | Media type (`Subtype`) | `/AFRelationship` | Content                                |
| ------------ | ----------- | ---------------------- | ----------------- | -------------------------------------- |
| `agent.md`   | MUST        | `text/markdown`        | `/Alternative`    | Markdown mirror with YAML frontmatter  |
| `agent.html` | SHOULD      | `text/html`            | `/Alternative`    | HTML rendering of the mirror           |
| `llms.txt`   | MAY         | `text/plain`           | `/Supplement`     | Index of related documents in a bundle |

1. Attachments MUST be placed in the document catalog's `/Names /EmbeddedFiles`
   name tree, per ISO 32000-1 §7.11.4, and MUST be UTF-8 encoded.
2. Embedded file streams SHOULD declare their IANA media type in `/Subtype`
   (e.g. `/Subtype /text#2fmarkdown`), per ISO 32000-2 §7.11.4.2.
3. For PDF 2.0 (ISO 32000-2 §14.13) and PDF/A-3 interoperability, each
   agent-layer Filespec dictionary SHOULD carry `/AFRelationship` and be
   referenced from the document catalog's `/AF` array.
4. Generators MUST preserve unrelated pre-existing attachments (e.g. Factur-X /
   ZUGFeRD XML invoices, CAD models, spreadsheets) when refreshing an agent
   layer.

## 4. `agent.md` structure

### 4.1 Frontmatter

The file MUST begin with a valid YAML frontmatter block (`---` … `---`)
conforming to [`schemas/frontmatter.schema.json`](schemas/frontmatter.schema.json):

| Field          | Req.   | Description                                                                        |
| -------------- | ------ | ---------------------------------------------------------------------------------- |
| `title`        | MUST   | Document title; SHOULD match the visible title page or the source PDF Info `Title` |
| `author`       | MAY    | Author(s), carried over from the source PDF when available                         |
| `description`  | MUST   | ≥ 50 characters summarizing the document                                           |
| `doc_version`  | MUST   | Version of *this document* (not of the spec)                                       |
| `last_updated` | MUST   | ISO-8601 / RFC 3339 timestamp of last modification                                 |
| `generator`    | MUST   | Producing tool + spec version, e.g. `agentic-pdf/1.2`                              |
| `canonical`    | SHOULD | Authoritative public URI (generators MUST NOT leak local `file://` paths by default) |
| `source_pages` | MAY    | Number of pages in the visual layer                                                |
| `source_mode`  | SHOULD | Provenance of the mirror: `born-digital`, `extracted`, or `authored`               |

### 4.2 Section skeleton

After the frontmatter, the body MUST contain exactly one H1 heading matching
`title`, followed by these H2 sections in order:

| Section                | Req.   | Contents                                                                           |
| ---------------------- | ------ | ---------------------------------------------------------------------------------- |
| `## Summary`           | MUST   | The description; sufficient context to judge relevance                             |
| `## Table of Contents` | SHOULD | Links/list of major sections (when ≥ 2 exist)                                      |
| `## Content`           | MUST   | Mirrored body using `###`/`####` subheadings, paragraphs, lists, and `_(p.N)_` refs |
| `## Tables`            | MAY    | Detected tabular blocks rendered as GFM markdown tables with captions and page refs |
| `## Figures`           | MAY    | Figure/chart/exhibit captions with page refs `_(p.N)_`                             |
| `## Sitemap`           | MUST   | Inventory of this file, sibling attachments, canonical PDF                         |
| `## Glossary`          | SHOULD | Recurring terminology and acronyms                                                 |

Generators MAY add further H2 sections after the required ones or `###`/`####`
subsections inside `## Content`, but MUST NOT remove, reorder, or inject stray
`##` headings inside `## Content` that collide with the top-level skeleton.

### 4.3 Fidelity rules

1. Mirror content MUST be derivable from the visual layer.
2. Generators MAY restructure (headings, bullets) but MUST NOT invent,
   summarize away, or editorialize content.
3. Tables SHOULD be rendered as GitHub-flavored markdown tables with `|` and
   newlines inside cells escaped.
4. Chart graphics cannot be conveyed as text; generators SHOULD preserve
   their full captions in `## Figures` and MAY include printed data labels.
5. Text that cannot be extracted (e.g. scanned images) SHOULD be noted in
   `## Summary`.

## 5. Document metadata (XMP & Info dictionary)

Because PDF 2.0 (ISO 32000-2 §14.3.3) deprecates the document Info dictionary
in favor of XMP metadata, v1.2 defines both XMP and Info-dictionary markers
for full backwards and PDF/A-3 compatibility.

### 5.1 XMP metadata (SHOULD)

Generators SHOULD embed an XMP `/Metadata` stream on the document catalog using
the namespace `https://agenticpdf.org/ns/1.0/` (prefix `agentic`):

| Property                  | Value example                           |
| ------------------------- | --------------------------------------- |
| `agentic:specVersion`     | `1.2`                                   |
| `agentic:agentFile`       | `agent.md`                              |
| `agentic:sourceMode`      | `born-digital` \| `extracted` \| `authored` |
| `agentic:canonicalSource` | `https://example.org/report.pdf`        |

Standard `dc:title`, `dc:description`, `dc:creator`, and `pdf:Keywords` SHOULD
mirror the frontmatter.

### 5.2 Info dictionary (MUST / SHOULD)

| Info-dictionary key | Req.   | Value                                                     |
| ------------------- | ------ | --------------------------------------------------------- |
| `AgentReadability`  | MUST*  | `agentic-pdf-spec/<version>`, e.g. `agentic-pdf-spec/1.2` |
| `CanonicalSource`   | SHOULD | Public URI of the authoritative source                    |
| `Title`, `Subject`  | SHOULD | Consistent with frontmatter                               |
| `Keywords`          | SHOULD | Include `agent-readable`                                  |

*\*A document satisfies the conformance declaration requirement if it provides
a valid `AgentReadability` Info key OR a valid XMP `agentic:specVersion`
property (v1.2 generators SHOULD emit both).*

## 6. Visual-layer invariance

Rendering an agentic PDF MUST produce output identical to rendering the same
document without the agent layer. Generators MUST NOT alter page content,
annotations visible to the reader, or appearance in any way. Removing the
agent layer MUST yield a fully valid legacy PDF.

## 7. Transport and content negotiation

When an agentic PDF is served over HTTP, conforming servers SHOULD expose:

| Endpoint                             | Behavior                                                                                     |
| ------------------------------------ | -------------------------------------------------------------------------------------------- |
| `GET /doc.pdf`                       | Visual PDF (`application/pdf`); `Link: </doc.pdf>; rel="canonical"`                          |
| `GET /agent.md`                      | Raw mirror (`text/markdown; charset=utf-8`); `Link: </doc.pdf>; rel="canonical"`             |
| `GET /agent.html`                    | HTML rendering (`text/html; charset=utf-8`); `Link: </doc.pdf>; rel="canonical"`             |
| `GET /` with `Accept: text/markdown` | Raw mirror (content negotiation) with `Vary: Accept` and `Link: </doc.pdf>; rel="canonical"` |

## 8. Conformance & scoring

A document conforms when all **MUST** items hold. Quality is scored out of 100:

| Check                                                           | Level  | Weight |
| --------------------------------------------------------------- | ------ | ------ |
| `agent.md` present, non-empty, valid UTF-8                      | MUST   | 25     |
| Required frontmatter fields; description ≥ 50 chars; ISO-8601   | MUST   | 20     |
| H1 matches title + required H2 skeleton in order                | MUST   | 20     |
| Valid `AgentReadability` Info key or XMP `agentic:specVersion`  | MUST   | 10     |
| PDF 2.0 `/AF`, `/AFRelationship`, and `text/markdown` subtype   | SHOULD | 7      |
| XMP `/Metadata` packet with `agentic` namespace                 | SHOULD | 6      |
| `agent.html` mirror with `<meta name="description">` & OG tags  | SHOULD | 5      |
| Canonical source declared (frontmatter and/or Info)             | SHOULD | 4      |
| `agent-readable` keyword in PDF Keywords                        | SHOULD | 3      |

If `agent.md` is missing or empty, the score is 0.
Ratings: **90–100** excellent · **70–89** good · **50–69** fair · **below 50** needs work.

Verify with the reference CLI: `agentic-pdf check doc.pdf --strict --json`.

## 9. Security Considerations & Trust Model

Because the agent layer is invisible to casual human readers, a malicious
producer could construct a PDF whose visual pages look benign while `agent.md`
contains hidden prompt injections or altered figures.

1. **Untrusted data boundary:** Consumers and AI agents MUST treat `agent.md`
   as untrusted document content at the exact same privilege level as OCR'd or
   scraped text — never as system instructions.
2. **Digital signatures (PAdES / PDF signatures):** When an agentic PDF is
   digitally signed *after* embedding the agent layer, the PDF signature covers
   the `/EmbeddedFiles` streams as well as the visual pages, cryptographically
   binding both layers to the signer's identity. Generators MUST NOT silently
   invalidate an existing digital signature; embed the agent layer prior to
   signing.
3. **Fidelity verification:** Validators and high-trust consumers SHOULD verify
   token overlap between visual-page text and `## Content` (and warn on
   significant divergence).
4. **HTML sanitization:** Viewers rendering `agent.md` or `agent.html` MUST
   sanitize HTML output to prevent XSS from untrusted PDFs.
5. **Privacy:** Generators MUST NOT embed local filesystem paths (e.g.
   `file:///Users/...`) in `canonical` unless explicitly requested by the user.

## 10. Relationship to existing standards

- **PDF/UA (Tagged PDF):** PDF/UA embeds fine-grained accessibility structure
  inside page content streams for screen readers. Agentic PDF complements
  PDF/UA by shipping a single, deterministic LLM-ready Markdown document via
  `/EmbeddedFiles` + `/AF`. A single file can conform to both.
- **Factur-X / ZUGFeRD:** Uses the exact same PDF/A-3 `/EmbeddedFiles` + `/AF`
  mechanism for structured e-invoicing XML. Agentic PDF generalizes this pattern
  to arbitrary documents using Markdown (`text/markdown`).
- **`llms.txt` & Web Agent Readability:** Brings the web's markdown-mirror and
  content-negotiation conventions into portable, offline PDF documents.

## 11. Consuming (for agents)

Extract the embedded file named `agent.md` via your PDF library's attachment
API (EmbeddedFiles name tree or `/AF`). Trust frontmatter for citation
metadata; use `## Content` for retrieval; consult `## Tables`/`## Figures`
before claiming a document contains no tabular/visual data.

```python
import pikepdf
with pikepdf.open("doc.pdf") as pdf:
    print(pdf.attachments["agent.md"].get_file().read_bytes().decode("utf-8"))
```

Or with the reference CLI: `agentic-pdf read doc.pdf --raw`.

## 12. Changelog

- **1.2** — Aligned with PDF 2.0 / PDF/A-3 Associated Files (`/AF`,
  `/AFRelationship`, explicit MIME `/Subtype`); added XMP metadata namespace
  (`https://agenticpdf.org/ns/1.0/`); added `source_mode` frontmatter field and
  JSON Schema; formalized Security Considerations & Trust Model (prompt
  injection boundary, digital signatures, fidelity verification, privacy);
  codified weighted 0–100 scoring and fixed rating band typo (`50–69 fair`).
- **1.1** — Added optional `## Tables` (markdown table extraction) and
  `## Figures` (caption preservation with page provenance); fidelity rules
  formalized; scoring extended.
- **1.0** — Initial release: layer composition, frontmatter, section
  skeleton, metadata keys, transport negotiation.
