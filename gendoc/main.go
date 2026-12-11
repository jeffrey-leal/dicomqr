// gendoc generates dicomqr-user-manual.docx and dicomqr-user-manual.md from
// embedded content. Run with: go run ./gendoc
package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image/png"
	"os"
	"strings"
	"time"
)

// ── XML helpers ───────────────────────────────────────────────────────────────

func esc(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// ── Document builder ──────────────────────────────────────────────────────────

type Doc struct {
	b              strings.Builder
	logoCX, logoCY int
	hasLogo        bool
}

func (d *Doc) w(s string) { d.b.WriteString(s) }

// runs converts text containing `backtick` spans into Word XML runs.
func (d *Doc) runs(text string) {
	parts := strings.Split(text, "`")
	for i, p := range parts {
		if p == "" {
			continue
		}
		if i%2 == 0 {
			d.w(`<w:r><w:t xml:space="preserve">` + esc(p) + `</w:t></w:r>`)
		} else {
			d.w(`<w:r><w:rPr>` +
				`<w:rFonts w:ascii="Courier New" w:hAnsi="Courier New"/>` +
				`<w:sz w:val="18"/><w:szCs w:val="18"/>` +
				`<w:shd w:val="clear" w:color="auto" w:fill="EBEBEB"/>` +
				`</w:rPr><w:t xml:space="preserve">` + esc(p) + `</w:t></w:r>`)
		}
	}
}

// Cover renders the title page: optional centred logo, title, subtitle, date,
// description, and a developer attribution line. The developer paragraph
// carries the cover section properties (page size, margins, vertical centring,
// no header/footer) so the running header and footer begin on the next section.
func (d *Doc) Cover(title, subtitle, date, description string) {
	if d.hasLogo {
		d.w(`<w:p><w:pPr><w:spacing w:before="0" w:after="240"/><w:jc w:val="center"/></w:pPr>`)
		d.w(`<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0">`)
		d.w(fmt.Sprintf(`<wp:extent cx="%d" cy="%d"/>`, d.logoCX, d.logoCY))
		d.w(`<wp:effectExtent l="0" t="0" r="0" b="0"/><wp:docPr id="1" name="Logo"/>`)
		d.w(`<wp:cNvGraphicFramePr><a:graphicFrameLocks noChangeAspect="1"/></wp:cNvGraphicFramePr>`)
		d.w(`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">`)
		d.w(`<pic:pic><pic:nvPicPr><pic:cNvPr id="0" name="logo.png"/><pic:cNvPicPr/></pic:nvPicPr>`)
		d.w(`<pic:blipFill><a:blip r:embed="rId6"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>`)
		d.w(`<pic:spPr><a:xfrm><a:off x="0" y="0"/>`)
		d.w(fmt.Sprintf(`<a:ext cx="%d" cy="%d"/>`, d.logoCX, d.logoCY))
		d.w(`</a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr>`)
		d.w(`</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`)
	}
	// Title.
	d.w(`<w:p><w:pPr><w:spacing w:before="0" w:after="120"/><w:jc w:val="center"/></w:pPr>` +
		`<w:r><w:rPr><w:b/><w:color w:val="2E74B5"/><w:sz w:val="72"/><w:szCs w:val="72"/></w:rPr>` +
		`<w:t xml:space="preserve">` + esc(title) + `</w:t></w:r></w:p>`)
	// Subtitle.
	d.w(`<w:p><w:pPr><w:spacing w:before="0" w:after="240"/><w:jc w:val="center"/></w:pPr>` +
		`<w:r><w:rPr><w:color w:val="595959"/><w:sz w:val="32"/><w:szCs w:val="32"/></w:rPr>` +
		`<w:t xml:space="preserve">` + esc(subtitle) + `</w:t></w:r></w:p>`)
	// Date.
	d.w(`<w:p><w:pPr><w:spacing w:before="0" w:after="240"/><w:jc w:val="center"/></w:pPr>` +
		`<w:r><w:rPr><w:color w:val="595959"/><w:sz w:val="24"/><w:szCs w:val="24"/></w:rPr>` +
		`<w:t xml:space="preserve">` + esc(date) + `</w:t></w:r></w:p>`)
	// Description.
	d.w(`<w:p><w:pPr><w:spacing w:before="0" w:after="480"/><w:jc w:val="center"/></w:pPr>` +
		`<w:r><w:t xml:space="preserve">` + esc(description) + `</w:t></w:r></w:p>`)

	// Developer line — carries the cover section properties so the body section
	// (with running header/footer) begins on the following page.
	dev := "Jeffrey Leal  ·  jeffrey.leal@gmail.com  ·  github.com/jeffrey-leal/dicomqr"
	d.w(`<w:p><w:pPr><w:spacing w:before="0" w:after="0"/><w:jc w:val="center"/>`)
	d.w(`<w:sectPr>` +
		`<w:pgSz w:w="12240" w:h="15840"/>` +
		`<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0"/>` +
		`<w:vAlign w:val="center"/>` +
		`</w:sectPr>`)
	d.w(`</w:pPr>`)
	d.w(`<w:r><w:rPr><w:sz w:val="20"/><w:szCs w:val="20"/></w:rPr>` +
		`<w:t xml:space="preserve">` + esc(dev) + `</w:t></w:r>`)
	d.w(`</w:p>`)
}

func (d *Doc) H1(text string) {
	d.w(`<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>` + esc(text) + `</w:t></w:r></w:p>`)
}
func (d *Doc) H2(text string) {
	d.w(`<w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>` + esc(text) + `</w:t></w:r></w:p>`)
}
func (d *Doc) H3(text string) {
	d.w(`<w:p><w:pPr><w:pStyle w:val="Heading3"/></w:pPr><w:r><w:t>` + esc(text) + `</w:t></w:r></w:p>`)
}
func (d *Doc) P(text string) {
	d.w(`<w:p>`)
	d.runs(text)
	d.w(`</w:p>`)
}
func (d *Doc) Bullet(text string) {
	d.w(`<w:p><w:pPr><w:pStyle w:val="ListBullet"/></w:pPr>`)
	d.runs(text)
	d.w(`</w:p>`)
}
func (d *Doc) Code(text string) {
	for _, line := range strings.Split(text, "\n") {
		d.w(`<w:p><w:pPr><w:pStyle w:val="Code"/></w:pPr>`)
		if line != "" {
			d.w(`<w:r><w:t xml:space="preserve">` + esc(line) + `</w:t></w:r>`)
		}
		d.w(`</w:p>`)
	}
}
func (d *Doc) Space() {
	d.w(`<w:p><w:pPr><w:spacing w:after="0"/></w:pPr></w:p>`)
}
func (d *Doc) PageBreak() {
	d.w(`<w:p><w:r><w:br w:type="page"/></w:r></w:p>`)
}

// tableN is the shared implementation for 2-, 3-, and 4-column tables.
// rows[0] is the header row; subsequent rows alternate light shading.
func (d *Doc) tableN(colWidths []int, rows [][]string) {
	border := `w:val="single" w:sz="4" w:space="0" w:color="BBBBBB"`
	d.w(`<w:tbl><w:tblPr>`)
	d.w(`<w:tblW w:w="0" w:type="auto"/>`)
	d.w(`<w:tblBorders>`)
	d.w(`<w:top ` + border + `/><w:left ` + border + `/><w:bottom ` + border + `/>` +
		`<w:right ` + border + `/><w:insideH ` + border + `/><w:insideV ` + border + `/>`)
	d.w(`</w:tblBorders>`)
	d.w(`<w:tblCellMar>` +
		`<w:top w:w="80" w:type="dxa"/><w:left w:w="140" w:type="dxa"/>` +
		`<w:bottom w:w="80" w:type="dxa"/><w:right w:w="140" w:type="dxa"/>` +
		`</w:tblCellMar>`)
	d.w(`</w:tblPr><w:tblGrid>`)
	for _, cw := range colWidths {
		d.w(fmt.Sprintf(`<w:gridCol w:w="%d"/>`, cw))
	}
	d.w(`</w:tblGrid>`)

	for i, row := range rows {
		isHdr := i == 0
		d.w(`<w:tr>`)
		for j, text := range row {
			cw := fmt.Sprintf("%d", colWidths[j])
			d.w(`<w:tc><w:tcPr><w:tcW w:w="` + cw + `" w:type="dxa"/>`)
			if isHdr {
				d.w(`<w:shd w:val="clear" w:color="auto" w:fill="2E74B5"/>`)
			} else if i%2 == 0 {
				d.w(`<w:shd w:val="clear" w:color="auto" w:fill="F5F5F5"/>`)
			}
			d.w(`</w:tcPr><w:p>`)
			if isHdr {
				d.w(`<w:r><w:rPr><w:b/><w:color w:val="FFFFFF"/>` +
					`<w:sz w:val="20"/><w:szCs w:val="20"/>` +
					`</w:rPr><w:t xml:space="preserve">` + esc(text) + `</w:t></w:r>`)
			} else {
				parts := strings.Split(text, "`")
				for k, p := range parts {
					if p == "" {
						continue
					}
					if k%2 == 0 {
						d.w(`<w:r><w:t xml:space="preserve">` + esc(p) + `</w:t></w:r>`)
					} else {
						d.w(`<w:r><w:rPr>` +
							`<w:rFonts w:ascii="Courier New" w:hAnsi="Courier New"/>` +
							`<w:sz w:val="18"/><w:szCs w:val="18"/>` +
							`<w:shd w:val="clear" w:color="auto" w:fill="EBEBEB"/>` +
							`</w:rPr><w:t xml:space="preserve">` + esc(p) + `</w:t></w:r>`)
					}
				}
			}
			d.w(`</w:p></w:tc>`)
		}
		d.w(`</w:tr>`)
	}
	d.w(`</w:tbl><w:p/>`)
}

type Row struct{ A, B string }

func (d *Doc) Table(rows []Row) {
	data := make([][]string, len(rows))
	for i, r := range rows {
		data[i] = []string{r.A, r.B}
	}
	d.tableN([]int{2700, 6300}, data)
}

// selectionClickRows is the click/modifier table shared by the Query Results
// section and the Keyboard Shortcuts chapter, so the two can never disagree.
var selectionClickRows = []Row{
	{"Mouse", "Action"},
	{"Click", "Select that row (and everything beneath it), deselecting everything else. Clicking the row that is the only selection deselects it."},
	{"Ctrl+click", "Add the row to the selection, or remove it if it is already selected; the rest of the selection is untouched."},
	{"Shift+click", "Select every row from the last click to this one, replacing the selection."},
	{"Ctrl+Shift+click", "Add every row from the last click to this one to the existing selection."},
}

type Row3 struct{ A, B, C string }

func (d *Doc) Table3(rows []Row3) {
	data := make([][]string, len(rows))
	for i, r := range rows {
		data[i] = []string{r.A, r.B, r.C}
	}
	d.tableN([]int{2200, 1600, 5200}, data)
}

type Row4 struct{ A, B, C, D string }

func (d *Doc) Table4(rows []Row4) {
	data := make([][]string, len(rows))
	for i, r := range rows {
		data[i] = []string{r.A, r.B, r.C, r.D}
	}
	d.tableN([]int{2500, 1800, 1200, 3500}, data)
}

// ── Formatter interface ───────────────────────────────────────────────────────

type Formatter interface {
	Cover(title, subtitle, date, description string)
	H1(string)
	H2(string)
	H3(string)
	P(string)
	Bullet(string)
	Code(string)
	Table([]Row)
	Table3([]Row3)
	Table4([]Row4)
	Space()
	PageBreak()
}

// ── Markdown builder ──────────────────────────────────────────────────────────

type MDDoc struct{ b strings.Builder }

func (d *MDDoc) w(s string) { d.b.WriteString(s) }

func (d *MDDoc) Cover(title, subtitle, date, description string) {
	d.w("# " + title + "\n\n")
	d.w("**" + subtitle + "**\n\n")
	d.w(date + "\n\n")
	d.w(description + "\n\n---\n\n")
}
func (d *MDDoc) H1(text string)     { d.w("\n## " + text + "\n\n") }
func (d *MDDoc) H2(text string)     { d.w("\n### " + text + "\n\n") }
func (d *MDDoc) H3(text string)     { d.w("\n#### " + text + "\n\n") }
func (d *MDDoc) P(text string)      { d.w(text + "\n\n") }
func (d *MDDoc) Bullet(text string) { d.w("- " + text + "\n") }
func (d *MDDoc) Space()             {}
func (d *MDDoc) PageBreak()         { d.w("\n---\n\n") }
func (d *MDDoc) Code(text string)   { d.w("```\n" + text + "\n```\n\n") }

func (d *MDDoc) Table(rows []Row) {
	if len(rows) == 0 {
		return
	}
	d.w("| " + rows[0].A + " | " + rows[0].B + " |\n")
	d.w("|---|---|\n")
	for _, row := range rows[1:] {
		d.w("| " + row.A + " | " + row.B + " |\n")
	}
	d.w("\n")
}

func (d *MDDoc) Table3(rows []Row3) {
	if len(rows) == 0 {
		return
	}
	d.w("| " + rows[0].A + " | " + rows[0].B + " | " + rows[0].C + " |\n")
	d.w("|---|---|---|\n")
	for _, row := range rows[1:] {
		d.w("| " + row.A + " | " + row.B + " | " + row.C + " |\n")
	}
	d.w("\n")
}

func (d *MDDoc) Table4(rows []Row4) {
	if len(rows) == 0 {
		return
	}
	d.w("| " + rows[0].A + " | " + rows[0].B + " | " + rows[0].C + " | " + rows[0].D + " |\n")
	d.w("|---|---|---|---|\n")
	for _, row := range rows[1:] {
		d.w("| " + row.A + " | " + row.B + " | " + row.C + " | " + row.D + " |\n")
	}
	d.w("\n")
}

// ── Static XML parts ──────────────────────────────────────────────────────────

const contentTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Default Extension="png" ContentType="image/png"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
  <Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>
  <Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>
  <Override PartName="/word/settings.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml"/>
  <Override PartName="/word/header1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/>
  <Override PartName="/word/footer1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml"/>
  <Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>
</Types>`

const rootRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>
</Relationships>`

const wordRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>
  <Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/settings" Target="settings.xml"/>
  <Relationship Id="rId4" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/header" Target="header1.xml"/>
  <Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer" Target="footer1.xml"/>
  <Relationship Id="rId6" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/>
</Relationships>`

const settings = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:defaultTabStop w:val="720"/>
  <w:compat>
    <w:compatSetting w:name="compatibilityMode" w:uri="http://schemas.microsoft.com/office/word" w:val="15"/>
  </w:compat>
</w:settings>`

const numbering = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:abstractNum w:abstractNumId="0">
    <w:multiLevelType w:val="hybridMultilevel"/>
    <w:lvl w:ilvl="0">
      <w:start w:val="1"/>
      <w:numFmt w:val="bullet"/>
      <w:lvlText w:val="&#x2022;"/>
      <w:lvlJc w:val="left"/>
      <w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr>
      <w:rPr><w:rFonts w:ascii="Arial" w:hAnsi="Arial"/><w:sz w:val="22"/></w:rPr>
    </w:lvl>
  </w:abstractNum>
  <w:num w:numId="1">
    <w:abstractNumId w:val="0"/>
  </w:num>
</w:numbering>`

// header1: software name left, page number right, horizontal rule below.
const header1 = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:hdr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:p>
    <w:pPr>
      <w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="auto"/></w:pBdr>
      <w:tabs><w:tab w:val="right" w:pos="9360"/></w:tabs>
      <w:spacing w:after="0"/>
    </w:pPr>
    <w:r><w:t>dicomqr</w:t></w:r>
    <w:r><w:tab/></w:r>
    <w:r><w:t xml:space="preserve">Page: </w:t></w:r>
    <w:r><w:fldChar w:fldCharType="begin"/></w:r>
    <w:r><w:instrText xml:space="preserve"> PAGE </w:instrText></w:r>
    <w:r><w:fldChar w:fldCharType="end"/></w:r>
  </w:p>
</w:hdr>`

// footer1: application description left, horizontal rule above.
const footer1 = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:ftr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:p>
    <w:pPr>
      <w:pBdr><w:top w:val="single" w:sz="6" w:space="1" w:color="auto"/></w:pBdr>
      <w:spacing w:after="0"/>
      <w:jc w:val="left"/>
    </w:pPr>
    <w:r><w:rPr><w:sz w:val="16"/><w:szCs w:val="16"/></w:rPr><w:t>dicomqr &#x2014; DICOM Query &amp; Retrieve Tool</w:t></w:r>
  </w:p>
</w:ftr>`

const coreProps = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<cp:coreProperties
  xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties"
  xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:title>dicomqr User Manual</dc:title>
  <dc:creator>Jeffrey Leal</dc:creator>
</cp:coreProperties>`

const stylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:docDefaults>
    <w:rPrDefault>
      <w:rPr>
        <w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:cs="Calibri"/>
        <w:sz w:val="22"/><w:szCs w:val="22"/>
        <w:lang w:val="en-US"/>
      </w:rPr>
    </w:rPrDefault>
    <w:pPrDefault>
      <w:pPr>
        <w:spacing w:after="160" w:line="259" w:lineRule="auto"/>
      </w:pPr>
    </w:pPrDefault>
  </w:docDefaults>

  <w:style w:type="paragraph" w:default="1" w:styleId="Normal">
    <w:name w:val="Normal"/>
  </w:style>

  <w:style w:type="paragraph" w:styleId="Heading1">
    <w:name w:val="heading 1"/>
    <w:basedOn w:val="Normal"/>
    <w:next w:val="Normal"/>
    <w:pPr>
      <w:keepNext/>
      <w:spacing w:before="480" w:after="120"/>
      <w:outlineLvl w:val="0"/>
    </w:pPr>
    <w:rPr>
      <w:b/>
      <w:color w:val="2E74B5"/>
      <w:sz w:val="40"/><w:szCs w:val="40"/>
    </w:rPr>
  </w:style>

  <w:style w:type="paragraph" w:styleId="Heading2">
    <w:name w:val="heading 2"/>
    <w:basedOn w:val="Normal"/>
    <w:next w:val="Normal"/>
    <w:pPr>
      <w:keepNext/>
      <w:spacing w:before="320" w:after="80"/>
      <w:outlineLvl w:val="1"/>
    </w:pPr>
    <w:rPr>
      <w:b/>
      <w:color w:val="2E74B5"/>
      <w:sz w:val="28"/><w:szCs w:val="28"/>
    </w:rPr>
  </w:style>

  <w:style w:type="paragraph" w:styleId="Heading3">
    <w:name w:val="heading 3"/>
    <w:basedOn w:val="Normal"/>
    <w:next w:val="Normal"/>
    <w:pPr>
      <w:keepNext/>
      <w:spacing w:before="200" w:after="40"/>
      <w:outlineLvl w:val="2"/>
    </w:pPr>
    <w:rPr>
      <w:b/>
      <w:color w:val="595959"/>
      <w:sz w:val="24"/><w:szCs w:val="24"/>
    </w:rPr>
  </w:style>

  <w:style w:type="paragraph" w:styleId="Code">
    <w:name w:val="Code"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr>
      <w:spacing w:before="40" w:after="40" w:line="240" w:lineRule="auto"/>
      <w:ind w:left="400" w:right="400"/>
      <w:shd w:val="clear" w:color="auto" w:fill="F2F2F2"/>
      <w:pBdr>
        <w:left w:val="single" w:sz="12" w:space="4" w:color="AAAAAA"/>
      </w:pBdr>
    </w:pPr>
    <w:rPr>
      <w:rFonts w:ascii="Courier New" w:hAnsi="Courier New" w:cs="Courier New"/>
      <w:sz w:val="18"/><w:szCs w:val="18"/>
    </w:rPr>
  </w:style>

  <w:style w:type="paragraph" w:styleId="ListBullet">
    <w:name w:val="List Bullet"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr>
      <w:numPr>
        <w:ilvl w:val="0"/>
        <w:numId w:val="1"/>
      </w:numPr>
      <w:spacing w:before="0" w:after="80"/>
    </w:pPr>
  </w:style>
</w:styles>`

// ── Document content ──────────────────────────────────────────────────────────

func buildContent(d Formatter) {

	d.Cover("dicomqr", "User Manual  v1.27.0",
		time.Now().Format("January 2, 2006"),
		"A Windows desktop application for querying, retrieving, and managing DICOM medical imaging studies.")

	// 1. Overview
	d.H1("1  Overview")
	d.P("dicomqr is a Windows desktop application for querying, retrieving, and managing DICOM medical imaging studies. It communicates with PACS servers using standard DICOM networking services and includes tools for browsing, previewing, importing, routing, and deleting local DICOM files.")
	d.P("Key capabilities:")
	d.Bullet("Connect to any DICOM-compatible PACS server using configurable server profiles")
	d.Bullet("Search for studies by patient name, patient ID, accession number, study or series description, date range, and modality")
	d.Bullet("Browse query results in an expandable Patient > Study > Series tree, sorted alphabetically, chronologically, and numerically")
	d.Bullet("Retrieve entire studies or individual series to a local folder using C-MOVE or C-GET")
	d.Bullet("Automatically organise downloaded files by patient, study, and series")
	d.Bullet("Query a Modality Worklist server independently of the active PACS connection")
	d.Bullet("Browse local DICOM files in the download folder — backed by a persistent index so the tree survives restarts — and push them to any PACS via C-STORE or delete them")
	d.Bullet("Preview DICOM images in the built-in viewer with interactive window/level, zoom and pan, modality-specific W/L presets, colour maps for PET/SPECT, DICOM annotation overlays, DICOM overlay plane compositing, and study overview grids; decodes JPEG Baseline, JPEG Lossless, JPEG 2000, and uncompressed pixel data")
	d.Bullet("View Structured Reports (SR), Key Object Selections (KO), and other non-image DICOM objects in a dedicated scrollable document viewer that renders the SR Content Sequence as formatted text")
	d.Bullet("Import DICOM files from external folders into the organised download folder")
	d.Bullet("Support for multiple saved server profiles with independent connection and retrieve settings")
	d.Bullet("Optionally require a specific uncompressed transfer syntax per server profile — Explicit or Implicit VR Little Endian — guaranteed on disk: the server sends it directly, or files arriving in a decodable syntax (JPEG Baseline/Extended, JPEG 2000, the other uncompressed VR) are converted on receipt; objects that can be neither delivered nor converted are skipped and reported while the rest of the study is retrieved")
	d.Bullet("Automatic wildcard search — trailing `*` appended to text fields so partial names match without manual wildcarding")
	d.Bullet("Customisable appearance — selection colour, font style, external viewer path, and window size are remembered between sessions")

	// 2. Getting Started
	d.H1("2  Getting Started")

	d.H2("2.1  System Requirements")
	d.Bullet("Windows 10 or later (64-bit)")
	d.Bullet("Network access to a DICOM PACS server")
	d.Bullet("A configured PACS that accepts DICOM associations from this workstation")

	d.H2("2.2  PACS Registration")
	d.P("Before connecting, the PACS administrator must register this workstation as a known Application Entity (AE). The required details are shown in Help > Client info… once the application is running:")
	d.Table3([]Row3{
		{"Field", "Default", "Description"},
		{"Local AE Title", "DICOMQR", "The name the PACS uses to identify this workstation."},
		{"Local SCP port", "11112", "The TCP port on which dicomqr listens for incoming file transfers."},
		{"Local IP", "Detected automatically", "The IP address of this workstation as seen by the PACS."},
	})
	d.P("The AE Title and port can be changed in File > Preferences… > SCP & Network.")
	d.P("For C-MOVE file retrieval to work, the PACS must be able to initiate an outbound TCP connection from its own network address to the Local IP and Local SCP port shown in Client info. Ensure that any firewall on this workstation permits inbound connections on that port.")

	d.H2("2.3  Starting the Application")
	d.P("Double-click `dicomqr.exe` to launch the application. The main window opens on the Local Browse tab, showing the indexed contents of the download folder; the status bar shows the application version. The window reopens at the size and position it had when last closed, on the monitor it was left on — a window parked on a second display stays there across sessions. On a first run it opens at 60% of the screen width by 80% of its height on the primary display, centred vertically and left of centre horizontally, leaving the right-hand part of the screen clear for a viewer window or another application. Either way the window is kept wholly inside its monitor's work area, so it is never placed under the taskbar — and a position saved on a monitor that has since been disconnected moves to the nearest remaining display rather than opening out of reach.")
	d.P("Every other window behaves the same way: Preferences, the profile editors, the tag picker, View Tags, the image viewer, the study overview, the document viewer, the Activity Log, the Modification window and the mask review each reopen at the position and size they had when last closed, on the same monitor. Windows of one kind share a place, so a new viewer opens where the last one closed; one that would open exactly on top of a viewer already there is set slightly down and to the right. The image viewer keeps separate places for single images and for clips, since a clip viewer is taller to fit its playback controls and filmstrip. A window last left on a monitor that has since been disconnected opens on the nearest one. Message boxes and confirmations belong to the window that shows them and always appear over it.")
	d.P("When a new version supplies a modification profile or Tag Profile that is new, or has changed since you were last shown it, and yours differs or is missing, an Updated Default Profiles window opens over the main window. It lists those profiles: one you do not have starts ticked, and one that would replace yours starts unticked. Update selected installs the ticked ones exactly as Restore shipped profiles… in Preferences does (Section 14.2 and Section 14.3), keeping anything of yours it replaces. Not now leaves your profiles as they are. Either way the window does not open again for those profiles until a later version changes them.")

	// 3. The Main Window
	d.H1("3  The Main Window")
	d.P("The main window is divided into a connection panel at the top, a tab area in the centre, and a status bar at the bottom.")
	d.P("Connection panel — the topmost area, visible from all tabs. Left side: server profile selector, Filters button, Search button. Right side: Connect, Disconnect, and Test (C-ECHO) buttons. A second row shows the SCP status indicator.")
	d.P("Tab area — four tabs, in this order:")
	d.Table([]Row{
		{"Tab", "Purpose"},
		{"Local Browse", "Browse, preview, push, and delete files in the download folder."},
		{"PACS Query", "Search a remote PACS and retrieve studies."},
		{"Import", "Copy DICOM files from an external folder into the download folder."},
		{"Worklist", "Query a Modality Worklist server for scheduled procedures."},
	})
	d.P("The Local Browse tab is active when the application starts.")
	d.P("Status bar — the bottom strip. A coloured LED indicator precedes the status text. A clock shows the current date and time. A progress bar appears during queries and retrieves.")

	// 4. Connecting
	d.H1("4  Connecting to a PACS Server")

	d.H2("4.1  Server Profiles")
	d.P("A server profile stores the connection details for one PACS destination. Profiles are managed in File > Preferences… > SCP & Network. Each profile records:")
	d.Table([]Row{
		{"Field", "Description"},
		{"Profile name", "A label used to identify the server in the dropdown."},
		{"Remote AE Title", "The Application Entity Title of the PACS (case-sensitive)."},
		{"Host", "The hostname or IP address of the PACS server."},
		{"Port", "The TCP port on which the PACS listens (typically 104 or 11112)."},
		{"Info model", "The DICOM Query/Retrieve information model. `study` = Study Root (most common). `patient` = Patient Root. `patient-study-only` = legacy retired model used by some older systems; SERIES-level queries are not available with this model."},
		{"Retrieve method", "C-MOVE (default) instructs the PACS to push files to the local C-STORE SCP listener. C-GET requests that the PACS return files over the same association — no inbound port or PACS-side destination registration is required. Auto tries C-GET first and falls back to C-MOVE if the PACS rejects it."},
		{"Connect timeout", "Seconds to wait for the initial C-ECHO before reporting a failure. Default: 10 s."},
		{"Transfer syntax", "'As stored (server decides)' accepts whatever the PACS prefers — a JPEG 2000 archive will typically send JPEG 2000. The two uncompressed options guarantee every retrieved file ends up in exactly the selected syntax on disk — Explicit VR Little Endian (`1.2.840.10008.1.2.1`) or Implicit VR Little Endian (`1.2.840.10008.1.2`). Negotiation offers the required syntax first, so a transcoding-capable PACS sends it directly; a PACS that only serves objects in their stored form may instead send any syntax the application can decode (the other uncompressed VR, JPEG Baseline/Extended, JPEG 2000), and each such file is converted to the required syntax on receipt, before it reaches the download folder — in the background, after the server has been told the file arrived, so the transfer is not held up waiting for each conversion. The status bar reports how many files needed local conversion. Objects that cannot be obtained in the required syntax do not stop the retrieve: an object the server cannot deliver in any negotiable syntax (e.g. the archive stores JPEG-LS or RLE and does not transcode), or one that arrives but fails local conversion (e.g. a screenshot with undecodable pixel data), is skipped — reported in the Activity Log and counted in the completion status — while every deliverable object is retrieved and stored in the required syntax. Only when the server can deliver nothing at all in a negotiable syntax does an error dialog appear, naming the required syntax; switch the profile back to 'As stored' to retrieve such data in its stored form."},
		{"Parallel transfers", "How many studies or series a retrieve fetches at once, each on its own connection (association) to the server: 1 (the default) to 4. A retrieve is then shared across that many connections, which can shorten it considerably when the server answers each request slowly: several selected studies or series run side by side, and a selected study is split into its series, each fetched on a connection of its own and the largest first, so one large study is shared out too (a study with a single series, or one whose series the server cannot list, is fetched in one request as before). More than one helps only if the server allows several connections from this application's AE Title at the same time. DICOM gives no way to ask a server its limit, so the setting is yours to raise — use Test (Section 4.4) first. If the server refuses an extra connection, or one of them fails or stops responding, the retrieve carries on one at a time: the affected studies or series are fetched again, nothing is lost, and the completion status says so. Some servers accept several connections but still send C-MOVE deliveries one at a time, in which case a higher setting does no harm but gains nothing. The same setting applies when pushing files to this server (Section 8.5): a push is then sent over that many connections at once, with the same fallback to one."},
	})
	d.P("The first profile in the list is selected by default when the application starts.")

	d.H2("4.2  Connection Indicators")
	d.P("The coloured LED to the left of the status bar text shows the connection state:")
	d.Table([]Row{
		{"Colour", "Meaning"},
		{"Gray", "Disconnected"},
		{"Amber", "Connecting (C-ECHO in progress)"},
		{"Green", "Connected"},
	})
	d.P("A second indicator in the connection panel row below the server selector shows the embedded C-STORE SCP state:")
	d.Table([]Row{
		{"Colour", "Meaning"},
		{"Gray", "Not running"},
		{"Green", "Listening — shows the bound address and local AE Title"},
		{"Red", "Error — shows the error reason"},
	})

	d.H2("4.3  Connecting")
	d.P("Select a server profile from the dropdown in the server row, then click Connect (or select File > Connect). The application sends a C-ECHO to verify basic DICOM connectivity. If the C-ECHO succeeds, dicomqr starts the embedded C-STORE listener and the connection LED turns green.")
	d.P("If the C-ECHO fails, the status bar shows a connection error and the application remains disconnected.")
	d.P("If the SCP port is already in use — most often because a previous copy of dicomqr was force-closed — a dialog reports \"port N is already in use\". Close the other instance and click Connect again.")
	d.P("Choosing a different server in the dropdown ends the session with the current one: if connected (or still connecting), dicomqr disconnects — cancelling any query or retrieve in progress — and the Query Results tree is cleared, so studies found on one server are never offered for retrieve from another, where they may not exist. Click Connect to connect to the newly chosen server, then search again. If a retrieve is in progress, nothing happens until you confirm: a dialog asks whether to cancel the retrieve and switch, and answering No puts the dropdown back and lets the retrieve carry on. Files a cancelled retrieve has already received are kept.")

	d.H2("4.4  Testing Connectivity")
	d.P("Click Test (C-ECHO) at any time while connected to send a C-ECHO to the PACS. The status bar reports success or failure.")
	d.P("To find out whether a server accepts several connections at once before raising a profile's Parallel transfers, open the profile in File > Preferences… > SCP & Network, enter the number in Parallel transfers and click the Test button beside it. It opens that many connections together, sends a C-ECHO on each, and closes them only once all have answered, then lists each one: OK, refused (with the server's reason, such as \"local limit exceeded\"), or failed. Connecting first is not needed. A clean result shows the server accepts that many connections; it cannot show that a retrieve will get faster, since some servers send C-MOVE deliveries one at a time regardless.")

	d.H2("4.5  Disconnecting")
	d.P("Click Disconnect (or select File > Disconnect) to close the session. Any in-progress query is cancelled and the local SCP listener is stopped.")

	// 5. Searching
	d.H1("5  Searching for Studies")

	d.H2("5.1  Opening the Filters Panel")
	d.P("Click Filters ▾ in the server row to open the search criteria panel. The panel floats over the results tree and contains the search fields along with Connect, Search, Clear, and Close buttons. Click Filters ▾ again, or click Close inside the panel, to dismiss it. Values typed in the fields are preserved between open and close cycles.")
	d.P("Search is available only once you are connected. If you opened the panel before connecting, click Connect inside the panel: it connects to the server selected in the server row, exactly as the Connect button there does, and the panel stays open so you can carry on and search. Like the server row's Connect, it is unavailable while a connection is in progress or already established.")

	d.H2("5.2  Search Fields")
	d.Table([]Row{
		{"Field", "Description"},
		{"Patient Name", "Matches the DICOM Patient Name attribute. Supports DICOM wildcard characters: `*` matches any sequence of characters, `?` matches a single character. Format: FAMILY^GIVEN or a partial name with wildcards (e.g. DOE*). A trailing `*` is appended automatically if the value does not already end with one. Leave blank to match all patients."},
		{"Patient ID", "Matches the DICOM Patient ID (MRN). Supports wildcards. A trailing `*` is appended automatically. Leave blank to match all IDs."},
		{"Accession No", "Matches the DICOM Accession Number. Supports wildcards. A trailing `*` is appended automatically. Leave blank to match all accession numbers."},
		{"Study Description", "Lists only the studies whose Study Description contains this text, anywhere in it and whatever the case: `chest` finds CT CHEST W/O CONTRAST. Wildcards are not needed, and a `*` at either end is ignored. A study with no description is not listed. Leave blank to list every study."},
		{"Series Description", "Lists only the studies that hold a series whose Series Description contains this text, anywhere in it and whatever the case: `mprage` finds a study with a series called Sag T1 MPRAGE iso. Every kind of series counts, reports as well as images. Each study found is listed with all of its series, and the ones that matched are highlighted. Leave blank to list every study."},
		{"Study Date From", "The start of the study date range. Click the calendar icon to open a month-view date picker and select a date, or type directly into the field. Leave blank for no lower bound."},
		{"Study Date To", "The end of the study date range. Click the calendar icon to open a month-view date picker and select a date, or type directly into the field. Leave blank for no upper bound."},
		{"Modality", "Restricts results to one or more imaging modalities. Tick any combination: CT, MR, PT, NM, US, CR, DX, XA, RF. When multiple modalities are ticked, a separate query is sent for each and the results are merged. Leave all checkboxes unticked to include all modalities."},
	})
	d.P("At least one field other than Study Description and Series Description should be populated before searching. Sending a completely unconstrained query (all the other fields blank, no modalities ticked) may return a very large result set or be rejected by the PACS, so dicomqr asks you to confirm it first.")
	d.P("The two description fields work differently from the others: dicomqr applies them to what the PACS returns, rather than asking the PACS to. A DICOM server matches descriptions case-sensitively, so one asked for chest would leave out CT CHEST without saying so. This means a description shortens the list but not the query. On a busy PACS, combine it with a date range or a modality. If the PACS limits how many studies it returns, a matching study beyond that limit is not found.")
	d.P("Series Description also makes the search longer. DICOM has no way to ask which studies hold a given series, so dicomqr asks the PACS to list the series of each study the other fields found, one request per study. When that is more than 100 studies, it asks you to confirm first. The requests are shared across the connections allowed by the profile's Parallel transfers (Section 4.1), or sent over one while a retrieve is running. The field cannot be used with a profile whose information model is Patient/Study Only, which has no series.")

	d.H2("5.3  Running a Search")
	d.P("With the Filters panel open, click Search inside the panel, or click the Search button in the server row, or press Ctrl+Enter. The panel closes, the results tree clears, and the query is sent to the PACS. The status bar shows \"Querying…\" during the search and reports the number of studies returned when complete or, with a Study Description or Series Description entered, how many of them match.")
	d.P("A search for a Series Description shows its progress in the status bar, with a Cancel search button beside it. Cancelling keeps the studies found by then. If the PACS cannot list the series of some studies, or stops responding, the status bar says how many studies were not checked: any of those may also match.")
	d.P("A search cannot hang. Connecting gives up after the profile's Connect timeout, and once connected the search fails if the server sends nothing for 60 seconds; every match that arrives restarts the clock, so a long list that keeps coming is never cut off. If the server stops part-way, the studies already received are kept and the status bar says the list is incomplete and why, rather than reporting it as complete. The same limits apply when a study's series are listed and to worklist queries.")
	d.P("Pressing Enter while the cursor is in the Patient Name, Patient ID, Accession No, Study Description, or Series Description field also runs the search and closes the panel.")

	d.H2("5.4  Clearing the Search")
	d.P("Click Clear inside the Filters panel to reset all search fields to their defaults and clear the results tree. Alternatively, select Query > Clear results.")

	// 6. Results
	d.H1("6  Query Results")

	d.H2("6.1  Tree Structure")
	d.P("Results are displayed in an expandable tree with three levels:")
	d.P("Patient — one node per unique patient. The label shows the patient name and, where present, the patient ID in parentheses.")
	d.P("Study — one or more studies under each patient. The label shows the study date, study description, accession number, the set of modalities present in the study, and — when the PACS reports them — the study's size, e.g. \"(3 series, 412 images)\", so you can judge a retrieve before starting it. The counts are requested with every search (Number of Study Related Series and Instances); a PACS that does not supply them simply leaves them off.")
	d.P("Series — one or more series under each study. The label shows the series number, modality, series description, and image count.")
	d.P("Results are sorted automatically: patients alphabetically by name, studies within a patient chronologically by date (oldest first), and series within a study numerically by series number.")
	d.P("The tree starts fully collapsed after each search, except that a search for a Series Description opens the studies it found, with their series already loaded. Click the expand arrow next to a patient node to reveal its studies. Click the expand arrow next to a study node to load its series — dicomqr sends a separate C-FIND query to the PACS at this point to retrieve series-level information. The series list is fetched once per study per session; collapsing and re-expanding a study does not repeat the query. If that query fails — the server refuses it or the connection drops — the status bar says so and the study is not marked as loaded: collapse and expand it again to retry.")
	d.P("The Expand All and Collapse All buttons above the tree open or close every branch at once. Expand All does not ask the PACS for series, so a study whose series have not been loaded opens with nothing beneath it: collapse that study and expand it again to load them.")
	d.P("Large result sets are inserted into the tree in batches so the window stays responsive; the status bar shows a `Loading results… N/total` count while the batch is being added.")

	d.H2("6.2  Filtering Results")
	d.P("Type any text into the filter bar above the results tree. The tree shows only the studies that match, and highlights the rows that contain the text, in upper or lower case. A study matches when its own row contains the text or one of its series does, and it is shown with all of its series. When a patient's row contains the text, all of that patient's studies are shown. A patient with some studies hidden says so, for example \"(2 of 3 studies shown)\". Click Clear at the right of the filter bar to remove the filter and restore the full tree.")
	d.P("Whatever the filter hides is also deselected, so a retrieve never includes a study that is not on screen. Retrieving a patient with some studies hidden retrieves only the ones shown. Clearing the filter does not select the hidden studies again.")
	d.P("The filter acts on the already-loaded results and does not send a new query to the PACS. It can match a series only once that series has been loaded (Section 6.1). To search the series of every study, use the Series Description field instead (Section 5.2).")

	d.H2("6.3  Selecting Items for Retrieval")
	d.P("Click any row in the results tree to select it. Selected rows are highlighted using the colour and font style configured in Preferences > User Interface (by default, bold in the theme's primary accent colour — see Section 11.1). A plain click always replaces the selection: whatever was selected before is deselected. Clicking the row that is the only selection deselects it (a selected patient or study counts as one row together with the series beneath it); when several rows are selected, clicking one of them keeps just that one. Clicking the arrow beside a patient or study opens or closes it without changing the selection. Selecting more than one row takes a modifier key, as in Windows Explorer:")
	d.Table(selectionClickRows)
	d.P("Rows at any level (patient, study, or series) may be selected together. Selecting a patient or study also selects every series beneath it; Ctrl+click one of those series to deselect just that series — the patient or study is no longer treated as fully selected, but its other series stay selected.")
	d.P("A Shift range runs between series of the same study (or studies of the same patient). A Shift+click on a row that is not a sibling of the last click — a series in a different study, for example — selects just that row instead of guessing at a range across branches.")
	d.P("The Select All button (in the retrieve panel) selects every currently visible row and its loaded descendants; Clear Selection clears the entire selection. Pressing Esc also clears the current selection.")
	d.P("Series nodes are only visible after a study has been expanded. Expand a study first, then select individual series for retrieval.")
	d.P("Selection behaviour during retrieval:")
	d.Bullet("Patient node selected — all studies under that patient are retrieved.")
	d.Bullet("Study node selected — the entire study is retrieved as a single C-MOVE request.")
	d.Bullet("Series node(s) selected — each selected series is retrieved individually.")
	d.Bullet("Mixed selection — if a study and one or more of its series are both selected, the study-level retrieve takes precedence and the series are not sent as duplicate requests.")
	d.P("Press Ctrl+C to copy the full label text of any selected row to the clipboard.")

	d.H2("6.4  Right-Click Context Menu")
	d.P("Right-clicking any row in the results tree opens a context menu:")
	d.Table([]Row{
		{"Option", "Action"},
		{"Retrieve", "Retrieves the right-clicked node directly, regardless of the current selection."},
		{"Copy UID", "Copies the Study Instance UID or Series Instance UID of the row to the clipboard."},
		{"Copy label", "Copies the full display label of the row to the clipboard."},
	})

	// 7. Retrieving
	d.H1("7  Retrieving Files")

	d.H2("7.1  Prerequisites")
	d.P("The conditions required depend on the Retrieve method configured for the server profile (see Section 4.1).")
	d.P("For C-MOVE (default):")
	d.Bullet("The application must be connected to a PACS server (status bar shows \"Connected\").")
	d.Bullet("The embedded C-STORE listener must be running. It starts automatically when a connection is established.")
	d.Bullet("The PACS must have the local AE Title, IP address, and port registered as a known destination. See Section 2.2.")
	d.Bullet("The download folder must be configured. Click Browse… next to the Download to field in the retrieve panel.")
	d.Bullet("At least one item must be selected in the results tree.")
	d.P("For C-GET:")
	d.Bullet("The application must be connected to a PACS server.")
	d.Bullet("The download folder must be configured.")
	d.Bullet("At least one item must be selected.")
	d.P("No inbound SCP port or PACS-side destination AE registration is required for C-GET. The PACS returns files over the existing outbound connection.")
	d.P("For Auto: dicomqr attempts C-GET first. If the PACS rejects C-GET, it retries each item using C-MOVE. The C-MOVE prerequisites above apply as a fallback.")
	d.P("Regardless of method, dicomqr verifies that the download folder exists and is writable before a retrieve begins. If it is not, an error dialog is shown and no retrieve is started.")

	d.H2("7.2  Starting a Retrieve")
	d.P("Select one or more rows in the results tree, then click Retrieve Selected (or select Query > Retrieve Selected). dicomqr issues a retrieve request for each selected item using the method configured in the server profile:")
	d.Bullet("C-MOVE — dicomqr sends a C-MOVE request; the PACS pushes files to the local C-STORE SCP listener, which writes them to the download folder.")
	d.Bullet("C-GET — dicomqr sends a C-GET request; the PACS streams files back over the same association directly.")
	d.Bullet("Auto — dicomqr attempts C-GET; if the PACS rejects it, the request is retried using C-MOVE.")
	d.P("Selecting individual series retrieves each independently. Selecting a study retrieves all of its series in one request when the profile's Parallel transfers is 1 (Section 4.1). Above 1, dicomqr first lists the study's series and then fetches them separately, each series on a connection of its own and the largest first, so that one study is shared across the connections; the status bar shows 'Listing the series of N studies…' while it asks. A study with a single series, or one whose series the server does not list, is fetched in one request as before. A progress bar appears and advances as each study or series is transferred.")
	d.P("One retrieve runs at a time. Starting another while one is in progress — from the button, the menu, or the results tree's right-click — is refused with a message rather than queued: wait for the running retrieve to finish, or cancel it, then try again. Disconnecting cancels a retrieve in progress along with the connection.")

	d.H2("7.3  Progress")
	d.P("The progress bar tracks completion across every study and series being fetched, advancing as each finishes. When a study has been split into its series, each series counts in proportion to the number of images the server listed for it, so a two-image series does not move the bar as far as a 500-image one; where the server reports no counts, every series counts equally. For both C-MOVE and C-GET the bar also advances within a study as the server reports sub-operation progress. As each file arrives, the status bar briefly shows the path of the received file.")

	d.H2("7.4  Completion")
	d.P("When all files have been received successfully, the progress bar disappears and the status bar shows:")
	d.Code("Retrieved N files successfully")
	d.P("If one or more targets encountered a recoverable DICOM error (for example, a warning status from the PACS indicating that some sub-operations failed), the status bar shows the number of files received alongside the number of targets that had problems:")
	d.Code("Retrieved N files (X/Y targets had errors — see log)")
	d.P("In this case a dialog also appears offering to retry only the failed targets. Accepting re-runs the retrieve loop for just those items, leaving already-retrieved files in place. Details of the errors are written to `dicom.log` in `%USERPROFILE%\\.dicomqr\\`. The log records the DICOM protocol exchange — association negotiation (each presentation context with the offered and chosen transfer syntaxes, and any rejections), every DICOM message, and per-file receipt — and the two previous sessions are kept as `dicom.log.1` and `dicom.log.2`, so evidence of a failed or stalled transfer survives an application restart. For a deeper protocol investigation, starting dicomqr with the environment variable `DICOMQR_DICOMLOG_LEVEL=3` also records every network packet (PDU) and each step of the connection's state — too much to leave on routinely, since it slows large transfers.")
	d.P("When the profile requires a specific transfer syntax, the completion status also accounts for objects that could not be obtained in it — the retrieve continues past them rather than aborting. Files that arrived in a different syntax and were converted locally are counted as '(N converted locally to …)'. An object that arrives but cannot be converted (for example a screenshot or vendor graphic whose pixel data has no built-in decoder) is skipped — it never reaches the download folder — and the status appends '— N unconvertible object(s) skipped, see Activity Log'. An object the server could not deliver in any negotiable syntax appends '— N not delivered by the server, see Activity Log'. Each skipped or undelivered object is logged with its SOP Instance UID and series so it can be identified afterwards, and every file that does reach the download folder is guaranteed to be in the required syntax. Only when the server delivers nothing at all in a negotiable syntax (zero files received) does an error dialog appear, naming the required syntax and recommending the 'As stored' setting for that server.")
	d.P("Files that need converting are converted in the background once they have arrived, so the server can go straight on to the next file. When the server has finished, the retrieve waits for the last conversions before it reports — the status bar shows 'Converting N received file(s) to …' meanwhile — so every converted file is counted and appears in Local Browse. Because the server has already been told such a file arrived, a converted file that then cannot be saved (for example, a folder that cannot be created) is reported locally instead: the status appends '— N received file(s) could not be saved after conversion, see Activity Log'. If dicomqr is closed while conversions are still running, nothing is lost: the received files wait in the download folder and are converted, filed and indexed the next time dicomqr starts.")

	d.H2("7.5  Cancelling a Retrieve")
	d.P("Click Cancel in the retrieve panel (or select Query > Cancel retrieve) to abort an in-progress retrieval. Files that have already been written to disk are not removed. The status bar shows:")
	d.Code("Retrieve cancelled")

	// 8. Local Browse Tab
	d.H1("8  Local Browse Tab")
	d.P("The Local Browse tab lets you work with DICOM files already in the download folder — browse the tree, preview images, push to a remote PACS, convert series to NIfTI, or delete files — without running a query.")

	d.H2("8.1  The Persistent Index")
	d.P("The Local Browse tree is backed by a persistent index — a SQLite database file (`.dicomqr-index.db`) stored inside the download folder — so the Patient > Study > Series tree from the previous session appears immediately at startup, with no rescan. The index updates automatically when a retrieve or an import adds files, and each download folder carries its own index with it.")
	d.P("Click Scan to bring the tree and the index into line with what is actually on disk. dicomqr walks the download directory and reads only the files that are new, or whose size or timestamp shows they have changed since they were last read — every other file is already described in the index and does not need opening again. On a folder nothing has been added to, that makes a scan a matter of seconds even when the files are not already in the operating system's cache. The status line reports each stage and finishes by saying what changed, for example Found 12 studies, 100 series — 43 added, 2 removed. Use Scan whenever files were added to the folder outside the application.")
	d.P("Click Rebuild to read every file again and replace the index outright. Scan trusts what the index already says about a file, so Rebuild is the answer when it is the index you doubt rather than the folder — after copying files in by hand while the application was closed, for instance, or if the tree ever looks wrong in a way a Scan does not put right. It takes as long as a scan used to. If a scan cannot read part of the folder — a permissions problem, or a drive that has gone away mid-scan — it leaves the index alone rather than treating the files it could not see as deleted, and says so in the Activity Log. The folder button opens the download directory in Windows Explorer.")
	d.P("If files are removed outside the application, clicking or right-clicking an affected patient, study, or series verifies its files in the background and prunes the missing entries from both the tree and the index automatically.")

	d.H2("8.2  Filtering and Navigation")
	d.P("Type in the filter bar to narrow the tree to the studies that match, with the matching rows highlighted, as in the Query Results tree (Section 6.2). Every study on disk already has its series in the tree, so typing part of a series description finds every local study with such a series: `mprage`, for example. Expand All, Collapse All, and Clear buttons are provided. The filter acts on the already-loaded tree and does not rescan the disk.")
	d.P("Whatever the filter hides is also deselected, and a patient with some studies hidden stands for only the ones shown. Pushing, modifying, converting, or deleting therefore never touches a study that is not on screen.")

	d.H2("8.3  Previewing Images")
	d.P("Right-click any node and select Preview Images:")
	d.Bullet("Series node — opens the series viewer (see Section 8.3.1).")
	d.Bullet("Study node — opens the study overview grid (see Section 8.3.4).")
	d.Bullet("Patient node — Preview Images is disabled (too many files to be useful at this level).")

	d.H3("8.3.1  Series Viewer")
	d.P("The series viewer displays one image at a time and opens at the middle slice. It supports interactive window/level, zoom and pan, and slice navigation by mouse or keyboard.")
	d.P("Multi-frame files are navigated frame by frame. Most modalities (CT, MR) store one image per file, but ultrasound and nuclear medicine do not: an echo study stores each cine loop as a multi-frame file, and a SPECT reconstruction or projection set is one file holding the whole acquisition. A series containing any such file opens in chapter mode (see Section 8.3.7); a series of ordinary single-frame images keeps the plain one-position-per-image slider described here. Either way nothing is re-read from disk as you scroll: each file is parsed once and its frames decoded as they are reached.")
	d.P("The bottom bar contains an image counter (e.g. `45 / 120`, counting frames), a navigation slider, a Window preset dropdown (see Section 8.3.2), a Colour map dropdown (see Section 8.3.3), an Annotations checkbox (see Section 8.3.5), an Overlays checkbox (see Section 8.3.6, shown only when overlay planes are present), a Reset button, and an info label showing pixel dimensions and the current W/L values.")
	d.P("Multi-phase MR series — a series that covers the same stack of slice positions several times over, such as an in-phase/out-of-phase pair, the b-values of a diffusion acquisition, or dynamic timepoints — opens in phase mode: the slider spans one phase's slices, and a Phase dropdown appears at the left of the bottom bar naming each phase from what the files state (echo number and TE, the pulse-sequence name carrying a b-value, temporal position or acquisition number). Switching phases — from the dropdown, or by pressing P to cycle — keeps the slice, zoom, pan and window, so it toggles between phases at the same anatomical position; this is the flicker comparison an in/out-phase sequence is read with. A series without this structure (including localizers with mixed planes and bolus-tracking series, which repeat one position over time) keeps the ordinary slider covering every image.")
	d.P("Mouse controls:")
	d.Table([]Row{
		{"Action", "Effect"},
		{"Left-drag", "Adjust window/level — horizontal changes the window width, vertical changes the level (centre). The adjustment is anchored to the point where the drag began."},
		{"Right-drag", "Zoom — drag up to magnify, down to zoom out (up to 16×)."},
		{"Middle-drag", "Pan the image when zoomed in."},
		{"Mouse wheel", "Step to the previous / next slice in the series."},
		{"Double-click", "Reset zoom and pan to fit the window."},
	})
	d.P("Keyboard controls (while the viewer window is focused):")
	d.Table([]Row{
		{"Key", "Effect"},
		{"Up / Left / Page Up", "Previous slice."},
		{"Down / Right / Page Down", "Next slice."},
		{"`+` / `-`", "Zoom in / out."},
		{"P", "Next phase (multi-phase MR series only) — toggles at the same slice."},
		{"Home or F", "Reset zoom and pan to fit."},
		{"R", "Reset the window to the default (clears any preset or manual adjustment)."},
	})
	d.P("The Reset button resets both the view (zoom/pan) and the window to the default. Window/level changes made by dragging or by selecting a preset persist as you scroll through the series.")
	d.P("Compressed pixel data — the built-in viewer decodes JPEG Baseline, JPEG Lossless (Process 14 / SV1, common on ultrasound still captures), JPEG 2000 (lossless and lossy), and uncompressed (native) pixel data. Files stored in JPEG-LS or RLE Lossless formats cannot be decoded and display a message suggesting Open in Viewer; to view those, either use an external viewer or require an uncompressed transfer syntax in the server profile before retrieving (see Section 4.1). Note that JPEG Lossless support is view-only: a retrieve that requires an uncompressed transfer syntax still skips JPEG Lossless objects the server cannot convert (see Section 4.1).")

	d.H3("8.3.2  Window/Level Presets")
	d.P("The Window dropdown in the viewer bottom bar offers preset windows tailored to the image's modality. Selecting a preset applies it to the current slice and to subsequent slices until you adjust the window manually. Default restores the image's own window (from the DICOM Window tags, or an automatic 1st–99th percentile window when absent); Full range maps the entire pixel value range.")
	d.Table([]Row{
		{"Modality", "Presets offered"},
		{"CT", "Default, Full range, plus Hounsfield windows: Brain, Subdural, Soft tissue, Liver, Mediastinum, Bone, Lung."},
		{"PET (PT)", "Default, Full range, plus 0 → 75% / 50% / 40% / 30% / 20% windows expressed as a fraction of the peak value (a lower percentage raises contrast in low-uptake regions)."},
		{"MR", "Default, Full range, plus Lower / Higher / Highest contrast windows scaled relative to the image's own window (MR intensities have no absolute scale)."},
		{"Other", "Default, Full range, Lower contrast, Higher contrast."},
	})

	d.H3("8.3.3  Colour Maps")
	d.P("The Colour dropdown in the viewer bottom bar applies a colour lookup table to the windowed image — useful for nuclear-medicine studies (PET and SPECT/NM), which are conventionally read in pseudo-colour rather than grayscale. The colour map is applied on top of the current window/level and persists as you scroll through the series until you change it.")
	d.P("For PET (PT) and nuclear-medicine (NM) studies the viewer selects Hot Iron automatically; all other modalities default to Grayscale. The same default colour map is applied to the study overview thumbnails (Section 8.3.4) so the overview matches the viewer.")
	d.Table([]Row{
		{"Colour map", "Description"},
		{"Grayscale", "Standard grayscale (default for CT, MR, and most modalities)."},
		{"Inverse Grayscale", "Grayscale with the intensity ramp inverted."},
		{"Hot Iron", "Black → red → yellow → white. Default for PET/NM."},
		{"PET", "Black → blue → purple → red → orange → yellow → white."},
		{"Hot Metal Blue", "Like PET but with blue rising earlier (cool shadows, hot highlights)."},
		{"PET 20 Step", "The PET palette quantised into 20 discrete colour bands."},
	})
	d.P("Colour maps apply only to grayscale (monochrome) images; for images already stored in colour the dropdown is disabled. The maps are faithful renditions of the DICOM standard palettes intended for display and triage.")

	d.H3("8.3.4  Study Overview Grid")
	d.P("The overview window shows one thumbnail per series — the middle slice of each series rendered in parallel; for a series held in a single multi-frame file (typically SPECT/NM) that is the middle frame of the acquisition. Thumbnails flow from the top-left, wrapping into as many columns as fit the window, and reflow when the window is resized. Double-click any thumbnail to open that series in the full series viewer.")
	d.P("A series with nothing to display — SR, KO, PR and other non-image objects, or pixel data the built-in decoders cannot render — appears as a white tile with its modality in large bold black text instead of an image. Double-clicking the tile still opens the appropriate viewer for the series.")
	d.P("While the overview is generated, a progress dialog counts the series as they load — studies with thousands of images can take several seconds. Series previews show the same dialog while large image sets are scanned and sorted; the application remains responsive throughout.")

	d.H3("8.3.5  DICOM Annotation Overlay")
	d.P("When Annotations is checked in the series viewer, a four-corner overlay is drawn within the actual image area (never in the letterbox bars):")
	d.Table([]Row{
		{"Corner", "Content"},
		{"Top-left", "Patient name, MRN, date of birth, sex and age"},
		{"Top-right (right-aligned)", "Institution, study date/time, accession number, study description, referring physician"},
		{"Bottom-left", "Modality, series number and description, slice thickness, protocol"},
		{"Bottom-right (right-aligned)", "Instance number / total, slice location, pixel spacing, W/L values"},
	})
	d.P("Anatomical orientation markers (R/L, A/P, H/F) are centred on the four image edges and derived from the ImageOrientationPatient direction cosines in DICOM LPS patient coordinates.")
	d.P("The Annotations checkbox state persists between sessions.")

	d.H3("8.3.6  DICOM Overlay Planes")
	d.P("Some images — particularly CT and MR \"protocol\" series — contain one or more 1-bit bitmap overlay planes embedded in the DICOM file alongside the pixel data (groups 6000–60FE). These planes carry annotations such as scan limits, region-of-interest boundaries, or facility branding burned in at the modality.")
	d.P("When overlay planes are present, dicomqr composites them onto the image in opaque yellow after applying window/level, so they remain visible at any W/L setting. Multiple overlay planes are all composited in the same pass.")
	d.P("The Overlays checkbox in the viewer bottom bar toggles this compositing on and off. The checkbox is hidden for series that contain no overlay planes and appears automatically on the first frame in which overlays are detected. The toggle state persists between sessions.")
	d.P("Note: the obsolete encoding in which overlay bits are packed inside unused bits of the pixel data words (OverlayBitPosition > 0, retired in the DICOM 2004 edition) is not supported and is silently skipped.")

	d.H3("8.3.7  Cine Playback and Chapters")
	d.P("A series that contains a multi-frame instance opens in chapter mode: one chapter per instance, with the frame slider scoped to the chapter on screen rather than spanning the whole series. This is how ultrasound studies are meant to be read — an echo study is a set of independently playable cine loops, and a real one holds 88 clips and 85 stills across 173 instances, which flattened onto a single slider is one 5,256-position scrub with no seam between loops. A SPECT reconstruction or projection set, held in a single file, becomes a single chapter that plays as a cine through its slices.")
	d.P("Beneath the ordinary bottom bar, chapter mode adds a transport row and a filmstrip:")
	d.Table([]Row{
		{"Control", "Effect"},
		{"Play / Pause", "Plays the chapter on screen as a cine loop. Disabled for a still. Space does the same."},
		{"Sweep", "Plays forward then backward instead of looping back to the first frame. Set automatically when the file asks for it."},
		{"Rate", "Playback rate. Clip rate — the default — is whatever rate the file itself states; the fixed rates override it for that chapter."},
		{"Previous / Next chapter", "Steps to the neighbouring instance. Ctrl+Left and Ctrl+Right do the same."},
		{"Filmstrip", "One thumbnail per chapter — its middle frame — with the chapter's label and frame count. Click one to switch to it. The active chapter is outlined and is scrolled into view as you step through. The thumbnails fill in once the first image is on screen, so they never hold it up. Shown only when the series has more than one chapter."},
	})
	d.P("Each chapter remembers its own frame position, rate, sweep setting and whether it was playing, so leaving a loop and returning to it resumes where you were. The frame counter reads `Frame 31 / 72` within the chapter, and the chapter label beside the transport reads `Chapter 3 / 173`.")
	d.P("Playback rate is read from the file — RecommendedDisplayFrameRate, CineRate, FrameTime, FrameTimeVector or ActualFrameDuration, whichever it carries, in that order of preference — and a file stating none plays at 15 fps. Where the file states a preferred playback range (StartTrim / StopTrim), the loop is confined to it while the slider still spans every frame, so trimming never hides frames from you.")
	d.P("Chapter names come from whatever the file actually says: image comments, protocol name or a stated view code where present; failing those, what kind of ultrasound image it is (2D, Colour flow, PW Doppler, and combinations for duplex) taken from the region calibration sequence. Many vendors write none of the naming attributes on echo clips, in which case the thumbnail is what distinguishes one loop from another.")
	d.P("So that playback runs at the rate the clip asks for, the chapter on screen is decoded into memory in the background — a second or so for a long loop, less for a typical one — and plays from there. Buffering progress appears in the frame counter, and you can scrub and play before it finishes. One clip is held at a time; an unusually long one is capped, in which case the counter says which frames the loop is confined to, and the rest of the clip is still reachable by scrubbing.")
	d.P("On NVIDIA GPUs, dicomqr automatically turns off the graphics driver's \"Threaded optimization\" feature for its own executable at startup (it corrupts rendering when one window animates while others are open, appearing as streaks of light across the other window). This is written once to the NVIDIA driver profile — the same setting reachable manually via NVIDIA Control Panel > Manage 3D Settings > Program Settings — and takes effect at latest from the next launch. If streak artefacts ever appear regardless, check the Activity Log: a warning there means the driver profile could not be written and gives the manual steps.")

	d.H3("8.3.8  Structured Report Viewer")
	d.P("Series whose modality is SR (Structured Report), KO (Key Object Selection), AU (Audio), or PR (Presentation State) contain no pixel data and are automatically opened in the document viewer instead of the image viewer.")
	d.P("The document viewer window has three areas:")
	d.Bullet("Header — patient name, MRN, date of birth, sex and age; study date, accession number and description; modality, series information, content date/time, and the DICOM completion and verification status flags (e.g. COMPLETE · VERIFIED)")
	d.Bullet("Body — the SR Content Sequence rendered as scrollable formatted text. CONTAINER items appear as section headings; leaf items appear as labelled value pairs. Supported value types: TEXT, NUM (with measurement units), CODE, DATE, TIME, PNAME, UIDREF, IMAGE (shown as a UID reference), and nested CONTAINERs")
	d.Bullet("Footer — Prev / Next buttons to step through multi-file series; a counter showing the current document position; a Copy text button that places a plain-text version of the document body on the clipboard")
	d.P("The viewer opens at document 1 of the series and loads subsequent documents in the background as you navigate.")

	d.H2("8.4  Opening in External Viewer")
	d.P("Right-click a node and choose Open in Viewer to open the node's folder in the configured external DICOM viewer. The item is disabled when no viewer path is configured in Preferences. Open folder opens the folder in Windows Explorer instead.")

	d.H2("8.5  Pushing to a PACS")
	d.P("Right-click any node and select Push to PACS…, or select items and click Push Selected…, to send files to a remote PACS via C-STORE SCU.")
	d.P("A dialog appears with a destination selector (any configured server profile), a progress bar and per-file counter, and a Cancel button. The push opens its own connections and does not require the PACS tab to be connected. Cancel works throughout the push: it stops at once, and the dialog then says how many files were sent and how many were not. When every file has been sent, the dialog closes by itself and the Local Browse status line reports how many went to which server; if any file failed, the push was cancelled, or nothing was sent, it stays open with the counts and a Close button.")
	d.P("When the destination's profile has Parallel transfers above 1 (Section 4.1), the files are sent over that many connections at once, which can shorten a push considerably when the server takes a moment to store each file. Files of one series are kept on one connection where possible, and a large series is shared out so it does not run on alone. If the server refuses an extra connection, or one fails or stops responding, the push carries on one connection at a time: the files that connection had not yet sent go again, files already stored are not sent twice, and the dialog stays open to say so — the hint to lower that server's Parallel transfers. A file the server refuses on its own account is counted as failed and never causes this fallback.")
	d.P("A server that stops answering no longer holds a push forever: when a file has been waiting on the server with nothing moving on the connection for the Retrieve stall timeout (Preferences > SCP & Network, 120 seconds by default), that connection is abandoned and its unsent files reported as failed. A large file on a slow link is not affected, since its data is still moving.")
	d.P("Files are sent exactly as stored. The push reads each file's SOP class and transfer syntax first and offers the server exactly those, so any kind of DICOM object can be pushed: images, dose reports, structured reports, a vendor's private objects. When the server accepts a file's own transfer syntax, the stored bytes go out verbatim — no re-encoding, byte-perfect, including compressed files such as JPEG 2000. If the server accepts the file's SOP class only in an uncompressed syntax, the file is converted locally to it (on a temporary copy — the local file is never modified) and sent in that form. Compressed data is never sent under an uncompressed label. Converting is the slow part of such a push — a server that does not accept JPEG 2000 makes every file of a JPEG 2000 study go through it — so each file is converted while the previous one is being sent, and with Parallel transfers above 1, several are converted at once: one per connection, up to half the computer's processors, at low priority so the rest of the computer stays responsive.")
	d.P("A file is skipped and counted as failed when the server does not accept its SOP class at all, or accepts it only in a compressed syntax other than the file's own (a file can be converted to an uncompressed syntax, never into a different compression), or when its conversion fails. Every failed file is recorded in the Activity Log with the actual reason.")

	d.H2("8.6  Deleting Local Files")
	d.P("Right-click any node and select Delete…, or select items and click Delete Selected…, to permanently remove files from disk. A confirmation dialog shows the file count and total size. After deletion, empty directories are pruned and the deleted entries are removed from the tree and its index automatically — no rescan needed.")
	d.P("Warning: Deletion is permanent. Files are not moved to the Recycle Bin.")

	d.H2("8.7  Selection Controls")
	d.P("Selection works as in the Query Results tree (Section 6.3): a plain click selects one row and deselects everything else, Ctrl+click adds or removes a single row, Shift+click selects the range from the last click, and Ctrl+Shift+click adds that range to the selection. Selecting a patient or study selects every series beneath it — Ctrl+click one of those series to deselect just that series, leaving the rest of the patient or study selected.")
	d.Table([]Row{
		{"Control", "Action"},
		{"Select All", "Selects every patient, study, and series the filter shows."},
		{"Clear Selection", "Deselects everything."},
		{"Push Selected…", "Pushes all selected files to a chosen server."},
		{"Modify Selected…", "Runs a modification (de-identification) profile over exactly the selected files — choose the profile from the menu that opens above the button. See below."},
		{"Convert Selected…", "Converts exactly the selected series of one study to NIfTI (Section 8.9)."},
		{"Delete Selected…", "Deletes all selected files after confirmation."},
	})
	d.P("Modify Selected… is how to de-identify and export only some of a study's series: select them, click Modify Selected…, and choose a profile. The right-click Modification submenu always takes the whole patient or study it was opened on; Modify Selected… takes the selection instead, and opens the same Modification window (Section 14.3), whose header says how much of the study or patient is included — for example \"3 of 7 series selected\". Series chosen from one study make a study-level run, exported exactly as a right-click on that study would be, just with fewer series in it; a selection covering several studies of one patient makes a patient-level run. A selection spanning more than one patient is refused: an export stands in for a single patient under one export folder name, and the profile's set values — a new Patient Name, and the Patient ID that follows it — would give every patient in it the same identity. Run each patient separately instead.")

	d.H2("8.8  Tag Review and Export (View Tags)")
	d.P("Right-click any node and select View Tags to open the tag review window over exactly that node's files. The window presents the Patient → Study → Series → Instance hierarchy with every DICOM element of each instance, sequences nested item by item. Hovering a row shows the tag's DICOM dictionary entry (tag, name, keyword, VR, VM) and, when a Tag Profile lists the tag, the profile's name: the one whose colour the row shows, then any other profile that also lists it under Also in. Private tags, malformed VRs, and Tag Profile colours are styled as configured in Preferences (Section 14.2). The search bar filters the tree, Expand All / Collapse All control the branches, right-click offers Copy row and Copy value, and Ctrl+C copies the selected row.")
	d.P("Right-click an instance row and choose Export Tags… to write that image's complete element list to a CSV or JSON file — this is the application's only export function, deliberately scoped to a single image instance. The export always contains the instance's full tag set: an active search changes what the tree displays, never what is exported. Tags are written as [GGGG,EEEE], each field 4 hexadecimal digits left-filled with 0. CSV produces one row per element with columns Tag, VR, Name, Value; elements nested inside sequences show their path in the Tag column, e.g. [0040,0275] > Item 1 > [0040,0007]. JSON is an array of elements with sequence items nested inside their element. The native save dialog opens directly — the format is chosen with its file-type selector (Save as type). The Default export format preference (Section 14.3) decides which type is listed first and is used when the typed filename has no extension.")
	d.P("Exported tags use square brackets rather than DICOM's conventional parentheses deliberately: Excel silently parses a parenthesized tag like (0020,0001) as the negative number -20,001 (parentheses read as a negative sign, the comma as a thousands separator), while [0020,0001] is imported as plain text in every locale. The file therefore opens correctly in spreadsheets and stays free of formula artifacts in text editors; the on-screen tag tree keeps the standard (GGGG,EEEE) notation.")

	d.H2("8.9  Converting to NIfTI")
	d.P("Right-click a series or a study and choose Convert to NIfTI… to write its image volumes as NIfTI-1 files, the format most neuroimaging and research software reads (FSL, SPM, ANTs, 3D Slicer, nibabel, among others). A study converts every series in it. To convert only some of a study's series, select them and click Convert Selected… in the bottom bar. A run covers one study: a selection spanning studies is refused, as is a patient with more than one, since series numbers repeat between studies and their files would share one export folder.")
	d.P("The window that opens reads the files' headers first, then lists what will happen before anything is written: under Files to write, each file's name, the series it comes from, its dimensions in voxels and millimetres, its voxel type and scaling, and any caution about it; under Not converted, every series or part of one that will not become a file, and why. Nothing is written until you press Convert….")
	d.P("What becomes a file. One series of parallel slices becomes one 3-D file, named after the series number and description — for example 4_Arterial_3.0_Br40_3.nii.gz. A series that holds several volumes at the same slice positions becomes one file for each, told apart by a suffix: the echoes of an in/out-of-phase series (_e1, _e2), the b-values of a diffusion trace (_b50, _b800), the planes of a three-plane localiser (_ax, _cor, _sag). A SPECT or PET reconstruction stored as a single multi-frame file is converted from its frames.")
	d.P("Two kinds of series become one 4-D file instead, their volumes along a fourth dimension. A dynamic PET series is one file of all its time frames; the time between frames is recorded in the header when it never changes, and the sidecar lists each frame's start, duration, reference time and decay factor. A diffusion series whose images carry the standard b-value and gradient direction is one file of its b = 0 and directional volumes, in acquisition order, with FSL's .bval and .bvec files beside it — the gradient directions expressed along the file's own voxel axes, as FSL and dcm2niix expect. An isotropic (trace) image in the same series has no direction, so it becomes a 3-D file of its own, named with _iso. A diffusion series that carries no gradient directions in the standard tags (some scanners keep them in private ones) stays one 3-D file per b-value.")
	d.P("What is not converted, and listed with the reason: objects that are not images (reports, documents, presentation states); colour images; single images; cine loops and other multi-frame images that are not reconstructed volumes; SPECT projections, gated and planar NM images; and images with no position in the patient. Some series are refused because no single volume could hold them faithfully: a series in time at one slice position (bolus monitoring), a series with missing slices or uneven slice spacing, slices acquired with gantry tilt, a series whose images repeat slice positions with nothing in their headers to tell the sets apart, and a dynamic PET series whose time frames are not all present and complete — the reason names the frames missing or short, for example \"frames 10–15 are missing and frame 9 has 184 of its 297 slices\", which usually means the retrieve or the acquisition stopped early. Converting those would produce a file with the wrong geometry, or one that looks complete and is not, with no sign of it.")
	d.P("The voxel order and orientation match dcm2niix's, the converter most of this software is used with, so a script written for dcm2niix output reads these files the same way; on the sample series used to test this, every converted file was identical to dcm2niix's voxel for voxel. Voxel values are the stored values, with the rescale slope and intercept placed in the file's header for the reading software to apply, as dcm2niix does; a series whose rescale differs from slice to slice — or, in a 4-D file, from volume to volume — is written as 32-bit floating point with the rescale already applied. Philips images are scaled as dcm2niix scales them. Where the rescale is missing or does nothing (a slope of 1, an intercept of 0), the Real World Value Mapping supplies the scale instead. Philips MR images often carry no rescale at all, which makes that mapping their only scale. A rescale the image does state always takes precedence. The JSON sidecar records the mapping as PhilipsRWVSlope and PhilipsRWVIntercept. The header carries the patient-space orientation and no patient information.")
	d.P("Write a JSON sidecar, on by default, puts a .json file beside each NIfTI file holding the acquisition details its header has no room for, under the key names and units dcm2niix uses (times in seconds, activity in MBq), so scripts written for dcm2niix's sidecars read them unchanged. Its contents are a fixed list: the modality, scanner make, model and software; the series' number, description and image type; body part and patient position; the acquisition physics (field strength, sequence, echo, repetition and inversion times, flip angle and the like for MR; tube current, exposure, kVp and CTDIvol for CT; the tracer, injected activity, half-life, units, decay and other corrections, and the frame timing for PET); slice thickness, spacing and orientation; and four groups chosen to be included: the institution, department, station and device serial number; the series and acquisition time of day (never the date); the patient's weight and height; and the study, procedure and protocol descriptions. A name, ID, date or UID is never written, whatever the header holds. A value the header lacks is left out rather than guessed.")
	d.P("The Output section names where the files go: <output folder>\\<export folder name>. The output folder is NIfTI's own, set in Preferences (Section 14.3) and separate from the modification export folder; when none is set, the first folder chosen here is saved as the default. It must be outside the download folder, which holds DICOM files only. The export folder name defaults to nifti- followed by the date and time. Compress (.nii.gz), on by default, writes gzip-compressed files; unticked, plain .nii. Both checkboxes start from their Preferences defaults and apply to this run only.")
	d.P("The conversion runs in a window of its own showing which file is being written. Cancel stops it; files already written are kept, and the one being written is not, so no partial file is ever left behind. A conversion that writes every planned file closes its window by itself and reports in the Local Browse status line; one that was cancelled or where any file failed stays open to say so, listing each failure — the Activity Log has the details. Reading, decoding and compressing use up to half the computer's processors, at low priority.")

	// 9. Import Tab
	d.H1("9  Import Tab")
	d.P("The Import tab copies DICOM files from any folder into the organised download folder, applying the same Patient / Study / Series subfolder structure used by retrieval.")

	d.H2("9.1  Scanning a Source Folder")
	d.P("Type a source folder into the field, or click Browse… to choose one, then click Scan. dicomqr walks the folder and builds a tree of studies and series found in it. The destination folder (the configured download folder) is shown read-only below the source field.")
	d.P("The folder imported from is remembered: it is filled in when the application next starts, and the folder chooser opens there, so importing again from the same disc or department share is a click on Scan. Like every folder chooser in the application, it opens in front of the window that asked for it and starts at the folder currently in the field.")

	d.H2("9.2  Selecting and Importing")
	d.P("Click rows in the tree to select them, the same way as in the Query Results tree (Section 6.3): a plain click selects one row and deselects everything else, Ctrl+click adds or removes a row, Shift+click selects the range from the last click, and Ctrl+Shift+click adds that range. Selecting a patient or study selects every series beneath it; Ctrl+click one of those series to deselect just that series. Click Import Selected to copy the selected files. Files already present in the destination (same SOP Instance UID at the same destination path) are skipped; the status label reports imported, already-present, and failed counts.")
	d.P("Select All and Clear Selection buttons are provided. The filter bar narrows the tree in the same way as the other tabs (Section 6.2), and only what it shows is imported.")

	// 10. Worklist Tab
	d.H1("10  Worklist Tab")
	d.P("The Worklist tab queries a Modality Worklist server for scheduled imaging procedures. It operates independently of the PACS Query tab — it does not require a PACS connection and can target a different server (typically a RIS or MWL broker).")

	d.H2("10.1  Selecting a Worklist Server")
	d.P("Choose any configured server profile from the Worklist server dropdown. The dropdown updates when server profiles are added or removed in Preferences. The query connects to the selected profile's host, port, and AE Title for each query and releases the association immediately after.")
	d.P("Note: the Modality Worklist SOP class (1.2.840.10008.5.1.4.31) must be enabled on the target server. In most environments this is a separate system from the PACS — configure a server profile pointing to that system.")

	d.H2("10.2  Query Fields")
	d.Table([]Row{
		{"Field", "Description"},
		{"Patient Name", "Wildcard-capable patient name match. A trailing `*` is appended automatically. Leave blank to match all patients."},
		{"MRN", "Wildcard-capable Patient ID match."},
		{"Accession", "Wildcard-capable Accession Number match."},
		{"Modality", "Restricts results to one modality. Select (any) to include all modalities."},
		{"Scheduled date", "Today only (checked by default) — restricts to today's scheduled date. Uncheck to select a specific date using the calendar picker. Leave blank (unchecked, no date selected) to return all scheduled dates."},
	})
	d.P("Click Query Worklist or press Enter in any text field to run the query. While it runs, Cancel stops it. Click Clear to reset all fields and clear the results. A worklist server that does not answer is given up on after the profile's Connect timeout (to connect) or 60 seconds without a response, and the status label says so — Query Worklist is never left disabled.")

	d.H2("10.3  Results Table")
	d.P("Results are shown in a table with columns: Patient, MRN, Accession, Date, Time, Modality, Procedure, and Station. Click any row to select it.")
	d.P("Copy Accession and Copy Patient buttons copy the selected row's values to the clipboard. The status label shows the number of worklist items returned, or any error message — and, if the server stopped part-way, the items received with a note that the list is incomplete.")

	d.H2("10.4  Typical Use Cases")
	d.Bullet("Verify a scheduled procedure — query by patient name or accession to confirm an order reached the worklist server before the patient arrives at the scanner.")
	d.Bullet("Diagnose \"patient not on scanner\" — if a technologist cannot find a patient on the modality's worklist, query here; if the entry appears, the problem is in the scanner's MWL configuration; if it does not, the order was not transmitted to the worklist server.")
	d.Bullet("Look up an accession number — copy the accession and switch to PACS Query to search for the matching study.")

	// 11. Downloaded Files
	d.H1("11  Downloaded Files")
	d.P("Files are written to the folder specified in the Download to field. Within that folder, dicomqr creates a three-level subfolder structure:")
	d.Code("<Download folder>\\\n    <Patient Name> (<Patient ID>)\\\n        <Study Description> (<Study Date>)\\\n            <Series Description> (<Series Number>)\\\n                <SOP Instance UID>.dcm")
	d.P("For example:")
	d.Code("Downloads\\\n    Doe^John (MRN12345)\\\n        Chest CT (20240115)\\\n            Chest W Contrast (2)\\\n                1.2.840.10008.5.1.4.1.1.2.dcm")
	d.P("If a metadata field is absent from the DICOM file, the corresponding folder component falls back to a descriptive placeholder: Unknown Patient, Unknown Study, or Unknown Series. Characters that are not permitted in Windows file or folder names are replaced with underscores.")
	d.P("Each SOP Instance UID is unique, so files from different studies that share the same patient ID and series number are written to separate subfolders and are never overwritten.")

	// 12. Menus
	d.H1("12  Menus")

	d.H2("12.1  File Menu")
	d.Table([]Row{
		{"Item", "Description"},
		{"Connect", "Connects to the currently selected server profile."},
		{"Disconnect", "Ends the current session and stops the local SCP listener."},
		{"Preferences…", "Opens the Preferences window. See Section 14."},
		{"Quit", "Exits the application."},
	})

	d.H2("12.2  Query Menu")
	d.Table([]Row{
		{"Item", "Description"},
		{"Search", "Runs the current search."},
		{"Clear results", "Resets all search fields and removes all results from the tree."},
		{"Retrieve Selected", "Starts retrieval of all currently selected tree nodes."},
		{"Cancel retrieve", "Cancels an in-progress retrieval."},
	})

	d.H2("12.3  Help Menu")
	d.Table([]Row{
		{"Item", "Description"},
		{"Activity Log…", "Opens the in-app activity log (the last 5000 captured lines), always starting at the Errors only view — problems first, verbosity on demand. A step-wise level selector scales the view through Errors + warnings and Activity (one line per meaningful operation) up to Everything (full DICOM protocol detail); a filter box narrows the view to lines containing a substring, and a counter shows how many lines each severity holds. Both filters apply to the display only — capture is always complete, so raising the level retroactively reveals the full detail of something that already happened, and dicom.log always records everything. The list renders only the visible rows, so switching levels is instant even with the ring full; right-click any line to copy it. Buttons: Refresh (manual update), Copy Shown (copies the entire filtered view to the clipboard), Clear. The log auto-refreshes once per second while it is open, following the newest lines while you are at the bottom of the list. Scroll up to read earlier lines and the view holds still — a note beside the buttons says it is paused — until you scroll back to the bottom, when it catches up; Refresh, Clear, or changing the level or filter also brings it back to the newest line. It opens as its own window, so it can be moved, resized, or left open on a second monitor while you carry on working in the main window; choosing the menu item again brings the open log to the front rather than opening a second one."},
		{"About", "Displays the application version, build date, and library credits."},
		{"Client info…", "Displays the local AE Title, SCP port, and detected IP address."},
	})

	// 13. Keyboard Shortcuts
	d.H1("13  Keyboard Shortcuts")
	d.Table([]Row{
		{"Shortcut", "Action"},
		{"Ctrl+Enter", "Run the current search."},
		{"Ctrl+F", "Move focus to the Patient Name field in the Filters panel."},
		{"Ctrl+R", "Retrieve the currently selected items."},
		{"Ctrl+C", "Copy the full label of the currently selected result row to the clipboard."},
		{"Esc", "Clear the current selection in the results tree."},
	})
	d.P("In the Query Results, Local Browse and Import trees, clicks select as follows:")
	d.Table(selectionClickRows)

	// 14. Preferences
	d.H1("14  Preferences")
	d.P("Open Preferences from File > Preferences…. It is organized into three tabs — SCP & Network, User Interface, and Modification & Export. Changes take effect when Apply is clicked and are written immediately to disk.")
	d.P("Preferences opens as its own window, so it can be moved and resized, but the main window is dimmed and inactive while it is open: Apply writes back a complete snapshot of the settings, so anything changed underneath it would be silently overwritten. Closing Preferences also closes any modification-profile editor opened from it, since profile edits are only committed through Preferences' own Apply button.")
	d.P("The Server Profiles, Tag Profiles and Modification Profiles lists each have a grab bar directly beneath them. Drag it down to make the list taller, up to the point where every entry shows, or up to make it shorter; when the window is too short for the tab, the tab scrolls. Each list keeps the height it was given the next time Preferences opens, whether it was closed with Apply or Cancel.")

	d.H2("14.1  SCP & Network Tab")
	d.P("Everything DICOM-network related: the identity this workstation presents, where received files go, and the saved server profiles.")
	d.Table([]Row{
		{"Setting", "Description"},
		{"Local AE Title", "The AE Title this workstation presents during DICOM associations. Default: DICOMQR."},
		{"Local SCP port", "The TCP port on which the embedded C-STORE listener accepts incoming connections. Default: 11112."},
		{"Download folder", "The root folder where retrieved and imported DICOM files are written."},
		{"Retrieve stall timeout (s)", "Abort a retrieve when no progress response and no received file arrives for this many seconds. Blank uses the default (120 s); a negative value disables stall detection (e.g. for slow tape archives). A push uses the same limit: a connection on which nothing moves for this long while a file waits on the server is abandoned. See Appendix B."},
	})
	d.P("Changes to AE Title or SCP port take effect the next time a connection is established.")
	d.P("Server Profiles — lists all saved server profiles. Click Edit to modify, Delete to remove, or Add server… to create a new profile. The profile opens in its own window, which can be moved and resized; Save keeps the changes and Cancel discards them, and Preferences waits behind it until it closes. The Up/Down buttons reorder the list; the first profile is the default selection when the application starts.")
	d.P("Profile editor fields:")
	d.Table([]Row{
		{"Field", "Description"},
		{"Profile name", "A descriptive label shown in the server dropdown and the Worklist tab."},
		{"Remote AE Title", "The AE Title of the PACS or MWL server (case-sensitive, uppercase recommended)."},
		{"Host", "The hostname or IP address of the server."},
		{"Port", "The TCP port of the DICOM service (commonly 104 or 11112)."},
		{"Info model", "`study` — Study Root (default, most common). `patient` — Patient Root. `patient-study-only` — legacy retired model; SERIES-level lazy-load is suppressed automatically."},
		{"Retrieve method", "C-MOVE / C-GET / Auto — see Section 4.1."},
		{"Connect timeout", "Seconds before a connection attempt is considered failed."},
		{"Transfer syntax", "'As stored' or one of the two guaranteed uncompressed syntaxes (converted locally on receipt when the server does not send it) — see Section 4.1 for full details and caveats."},
		{"Parallel transfers", "How many connections to open to this server at once, 1–4 (blank = 1) — for a retrieve, how many studies or series it fetches together, a selected study being split into its series for this; for a push, how many connections the files are sent over. Test beside it opens that many connections together and reports which the server accepted — see Sections 4.1 and 4.4."},
	})

	d.H2("14.2  User Interface Tab")
	d.P("Appearance:")
	d.Table([]Row{
		{"Setting", "Description"},
		{"Colour theme", "Selects the colour theme pack: Default (the stock Fyne palette), Adwaita (the GNOME colour specification), or one of the four Catppuccin flavours — Latte (light), Frappé, Macchiato, and Mocha (dark). Default and Adwaita respond to the Light/Dark choice below; the Catppuccin flavours are fixed palettes, so the Theme radio is disabled while one is selected."},
		{"Theme", "Selects the light or dark variant of the colour theme (Default and Adwaita packs only)."},
		{"Tree font", "Selects the font used for results tree rows. Select (default) to use the application's built-in font."},
		{"Selection colour", "The colour applied to selected rows. Click Choose colour… to open a colour picker. If unset, selected rows follow the theme's primary accent colour."},
		{"Selection style", "The font style applied to selected rows: Bold and/or Italic."},
	})
	d.P("Image Viewer:")
	d.Table([]Row{
		{"Setting", "Description"},
		{"External viewer", "Full path to an external DICOM viewer executable. Click Browse… to locate it, or Auto-detect to search for MicroDicom or RadiAnt DICOM Viewer in the standard installation locations. When left empty, the Open in Viewer buttons and menu items are disabled."},
	})
	d.P("Tag Highlights — styling rules applied in the tag review window (Local Browse right-click > View Tags):")
	d.Table([]Row{
		{"Setting", "Description"},
		{"Private tags", "When Italicize is checked, private (odd-group) tags are rendered in italic."},
		{"Malformed tag", "The colour applied to tags whose value representation violates the DICOM standard. Default: red."},
	})
	d.P("Tag Profiles — named tag sets coloured in the View Tags window. Each profile has a name, a colour, an enabled checkbox, the modalities it applies to, and a tag list (one GGGG,EEEE per line in the editor). Modalities takes modality codes as files state them — CT, MR, NM, PT (not PET), US — separated by commas or spaces; a profile with codes there colours only files of those modalities, and one left empty colours every file. The Preferences list shows a restricted profile as, for example, \"CT files only\". Edit and Add profile… open the editor in its own window; a tag line that does not parse is reported without closing it, so nothing typed is lost. The first enabled profile containing a tag determines its colour; the malformed-tag highlight always takes precedence. Six profiles are supplied. PHI (orange) covers every attribute the DICOM standard's basic de-identification profile (PS3.15) acts on — names, identifiers, dates, institutions, free text, UIDs — plus overlay data, annotation text, the free-text fields the PHI check looks for, and Burned In Annotation, which says the pixels themselves may carry identity; private tags cannot be listed and are not covered. NM, PET, CT, MR and US each list the attributes of that modality's own image modules in the standard, leaving out those every image shares (patient, study, series, pixel format), so a highlighted row is one that belongs to the modality, and each applies only to files of its own modality. Some attributes belong to several modalities — the radiopharmaceutical fields to NM and PET, cardiac gating to MR, NM, PET and US, table height and convolution kernel to CT, NM and PET — and in each file they take that file's modality's colour. PHI applies to every file, and as the first profile it colours a tag it shares with a modality profile. PET also keeps the general fields its standardised uptake value is computed from (patient weight and size, acquisition time). The supplied profiles are installed only on the first run, so a settings.json written by an earlier version keeps its own. Restore shipped profiles… lists the profiles this version supplies and whether you have each one: not installed, the same as yours (colour and enabled setting are not compared), or different. Ticked profiles are installed: one you do not have is added in the place the supplied order gives it, and one you have takes the supplied tags and modalities while keeping your colour and enabled setting. Nothing is saved until Apply. The JSON wire format matches the dicomhdr application, so profile blocks can be copied between the two tools' settings files.")

	d.H2("14.3  Modification & Export Tab")
	d.P("Modification Profiles — the de-identification recipes applied from the Local Browse right-click Modification submenu or its Modify Selected… button. Profiles are stored in `%USERPROFILE%\\.dicomqr\\profiles.json` in the same format as the dicomtool CLI, so profile files can be copied between the two tools (with deliberate divergences: the dicomqr-only settings — Zip export, Flat export, Output transfer syntax, the export folder name, pixel masking, Remove overlay planes, Graphic annotations, Mark as de-identified, and Ignore SOP classes — are ignored by dicomtool, and dicomtool's maskrows parameter is not supported by dicomqr). The list shows each profile with its set/remove counts and per-modality override count. The Up/Down buttons reorder it, and the Modification submenu and the Modify Selected… menu list the profiles in the same order, so the ones used most can sit at the top; until the list is reordered it stays alphabetical. A new profile joins the end of the list, and a copy is placed just below the profile it was copied from. Edit opens the profile editor on that profile; Copy opens it on a new profile holding every one of that profile's settings, under a name such as \"base-deident copy\" — this is how a profile is built from another one; Add profile… starts an empty one. Restore shipped profiles… lists the profiles supplied with this version (base-deident and deident-US) and whether you have each one: not installed, the same as yours, or different. Ticked profiles are installed: one you do not have joins the end of the list, and one you have under the same name is replaced, with yours kept, renamed \"name (before restore)\", directly below it, so nothing is lost. The supplied profiles are otherwise installed only on the first run. Changes are committed to profiles.json only when Apply is clicked, and only when something actually changed — a hand-edited file is never rewritten gratuitously. If profiles.json cannot be parsed, the list is replaced by an explanatory message and Apply leaves the file untouched.")
	d.P("Every profile holds all of its own settings — nothing is inherited from another profile — so the editor shows exactly what a run will do, and a copy is independent of the profile it was made from: changing one never changes the other. Earlier versions let a profile name a base profile and add to it, which hid the base's settings from the editor and could never switch off anything the base switched on. Such profiles are converted automatically the first time this version starts, to the combined settings they have always run with, so no run changes; the original file is kept beside the new one as profiles-with-base-<date-time>.json, and the Activity Log names the profiles converted. A profile whose base no longer exists cannot be converted, because what it inherited is unknown: it is listed as needing review, refuses to run, and opens with a warning, and saving it after checking every setting makes it self-contained.")
	d.P("The profile editor opens as its own window, so it can be moved aside and resized — useful when working through a long removal list. Preferences waits behind it, dimmed, until it closes, since edits are only committed through Preferences' own Apply button.")
	d.P("Profile editor fields:")
	d.Table([]Row{
		{"Field", "Description"},
		{"Profile name", "The name shown in the Modification submenu."},
		{"Set values", "The tags whose values are replaced, one row each: the tag on the left, the value on the right, listed in the order the profile stores them — tags added through the picker join at the end. Choose tags… opens the tag picker to add rows (and, by unchecking, remove them). An empty value blanks the element rather than setting it. A value of [GGGG,EEEE] copies whatever this profile sets that tag to — see below. Values are checked against the tag's DICOM value representation on save, so a date field will not accept a word."},
		{"Remove tags", "Tags deleted from every file — one per line, each shown with its name (0008,0080  Institution Name). Choose… opens the tag picker (see below) instead of typing tag numbers."},
		{"Birth date mask", "8-character positional pattern applied to Patient Birth Date: digit positions replace, any other character preserves the original digit (e.g. YYYY0101 keeps the year and sets January 1st). Empty = no masking. The mask rewrites the Patient Birth Date at the top of the file and nothing else — see the note below about Original Attributes Sequence."},
		{"Remap UIDs", "Replace every site-generated UID with a fresh consistent value — the same source UID always maps to the same replacement within a run, keeping cross-references intact. Standard and structural UIDs are never touched. This replaces the retired UID suffix option: a profile still carrying a uid entry — hand-authored, or shared from dicomtool — is refused when run, with a message naming Remap UIDs as the replacement. The entry itself is preserved in profiles.json and disclosed by the editor, never silently dropped: quietly ignoring it would export original UIDs from a profile whose author asked for them changed."},
		{"Remove private tags", "Delete all private (odd-group) tags."},
		{"Remove overlay planes", "Delete every overlay-plane group (6000–60FE). Overlay Data is a bitmap drawn over the image, and some equipment burns patient text into it; Remove private tags never touches these groups (they are even-numbered) and pixel masking writes only the image's own pixels, so this option is the one way to clear them. Off unless asked for, so a profile shared with dicomtool keeps its meaning."},
		{"Graphic annotations", "What an export keeps of the arrows, lines, outlines, measurements and text boxes a reviewer drew over an image. DICOM does not store these in the image: they are drawing instructions in a presentation state, a separate object (modality PR) that points at the images and tells a viewer what to draw over them. Keep, the default, exports them as they are, and the profile's Remove tags still apply to them. Keep shapes, remove text keeps every shape and removes every piece of text — the text boxes, and the descriptions of drawing layers and groups; a group's required name becomes GROUP and its number. A shape is only coordinates and identifies no one, while text is whatever the reviewer typed. The cost is that a measurement's number goes with its label, although the line it measured stays. An annotation that was only text is removed entirely. Remove takes out every annotation. None of the three changes what the presentation state says about display (window and level, zoom, rotation, shutters), or its identification such as its creator and creation date, which Remove tags governs. A note beneath the options appears when another setting undoes this one: Remove tags listing an annotation tag the choice keeps — a profile written before this setting existed removed annotations that way — or Ignore modalities skipping PR, which leaves no presentation state in the export at all. Remove in the shipped profiles, which also skip PR."},
		{"Shift dates (days)", "Shift every DA (Date) and DT (DateTime) field by this many days — negative, zero, or positive, at any nesting depth. DT time/fraction/timezone suffixes are preserved, and Patient Birth Date is never shifted (the birth date mask is that field's dedicated control)."},
		{"Fix VR", "Handling of value-representation violations: (off), correct, skip, or passthrough."},
		{"Output transfer syntax", "The transfer syntax exported files are written in. As stored (the default) copies each file's own encoding through untouched; Explicit VR Little Endian and Implicit VR Little Endian convert it, decompressing compressed pixel data on the way out. Only these two uncompressed targets are offered — the application can decompress but never compress. A file whose compression it cannot decode is reported as a failure rather than exported in the wrong syntax."},
		{"Mark as de-identified", "Record in every exported file that it has been de-identified, as the DICOM standard (PS3.15) expects: Patient Identity Removed (0012,0062) is set to YES, and De-identification Method (0012,0063) names the application, its version and the profile (for example \"dicomqr 1.27.0 profile base-deident\"). A file already de-identified once before keeps the method recorded then, with this run's added after it. When the run shifts dates by a non-zero number of days, Longitudinal Temporal Information Modified (0028,0303) is also set to MODIFIED, so a downstream system knows the dates are not the originals. If the profile's own Set values write any of these tags, the profile's value is kept. The option only labels the export: it removes nothing by itself, and a profile with nothing else to do is still refused. On in the shipped base-deident profile."},
		{"Zip export", "Pre-check the Modification dialog's Zip export option for runs with this profile — the run is written as a single <export folder name>.zip. The dialog checkbox still decides per run."},
		{"Flat export", "Pre-check the Modification dialog's Flat export option for runs with this profile — every file is written directly into the export root (or the archive root, with Zip export also set), with no patient/study/series folders, and named after its SOP Instance UID rather than kept under its source name. The dialog checkbox still decides per run."},
		{"Ignore image types", "Comma-separated values; a file whose ImageType (0008,0008) contains any of them is skipped entirely."},
		{"Ignore modalities", "Comma-separated values; a file whose Modality (0008,0060) matches one is skipped entirely."},
		{"Ignore SOP classes", "Comma-separated SOP Class UIDs; a file whose SOP Class UID (0008,0016) matches one is skipped entirely. This is the filter for scanned documents, dose and protocol pages and saved screens: they arrive as Secondary Capture objects (`1.2.840.10008.5.1.4.1.1.7`, or its multi-frame variants `.7.1` to `.7.4`) yet carry the study's imaging modality, so neither filter above sees them — one scanned form in the field carried no Image Type at all. The line beneath the field names each class typed, or says that an entry is not a UID. Also available inside a per-modality override, where it adds to the profile's list for that modality alone. Note what else is Secondary Capture: fused PET/CT renders, MIP cines, MR Care Bolus monitoring frames and an ultrasound study's measurement screens are all dropped by the same entry, and nothing in the header tells them from a document."},
		{"Pixel masking", "Areas of the image itself blanked in the export — see below. Add region adds a row; each row is a rectangle in percentages of the image, or the Outside ultrasound region rule, which takes its geometry from the file."},
	})
	d.P("The birth date mask and Original Attributes Sequence. The mask replaces the Patient Birth Date recorded at the top of the file. That is all an ordinary image carries — patient details are not repeated inside the nested structures that make up the rest of a DICOM file. There is one exception. A study that has already been de-identified somewhere else may carry an Original Attributes Sequence (0400,0561), which is a record of what that earlier process changed, and it holds the values as they were before. A real birth date can sit in that record while the visible Patient Birth Date reads as masked.")
	d.P("Both the profile editor and the Modification dialog show a note beside the Birth date mask when a profile masks the birth date without removing 0400,0561, naming the tag to add to Remove tags. It is advice, not an obstacle: most studies carry no such sequence, and neither the editor nor a run is blocked. The shipped profiles already remove it, so the note appears only on a profile written by hand or brought over from dicomtool. After a run, the completion summary reports how many exported files actually still carried a birth date inside a sequence — counted from the files themselves rather than inferred from the profile, so it is a statement about that export rather than a warning about a possibility.")
	d.H3("14.3.1  Masking Burned-In Patient Information")
	d.P("Some images carry patient identity in the pixels rather than in the tags: ultrasound machines print a banner across the top of every frame, and secondary captures are often photographs of a screen that included one. No tag rule can reach that text — removing Patient's Name from the header leaves the name that was drawn into the image. Pixel masking blanks those areas in the exported copy. The files in the download folder are never altered.")
	d.P("A region is either a rectangle or the Outside ultrasound region rule.")
	d.P("A region also carries how far it reaches. One defined in the profile editor applies to every image, which is what a profile-wide rule such as \"blank the top 8%\" should do. One drawn in the review window during a run (Section 8.9) can instead be limited to a single image, to the series being reviewed, or to one chapter within it — necessary because the images that need a hand-drawn rectangle are usually the ones whose layout is unique, and a rectangle that suits one of them will cover something important on the next.")
	d.P("A rectangle is given as percentages of each image's width and height — x and y locate its top-left corner, w and h its size — so 0, 0, 100, 8 blanks the top 8% of every image regardless of its resolution. Percentages rather than pixel coordinates matter because one study routinely mixes sizes: a rectangle measured on an 800×600 loop would miss the banner on a 1024×768 capture in the same export. Rectangles are rounded outward when they land between pixels, on the principle that half a row of leftover text is still identifiable.")
	d.P("Outside ultrasound region takes its geometry from the file instead. Ultrasound images declare the calibrated region their image data occupies, and the vendor's banner is always outside it — so this one rule masks the banner on files whose layout differs, without measuring anything. A study with two calibrated panes side by side (a duplex measurement) masks around both together, keeping the gap between them. A file of any other modality is not what the rule describes and passes through it untouched, so the rule is safe to leave in a profile used on mixed studies.")
	d.P("Ultrasound images that declare no calibrated region are usually analysis or measurement screens — a worksheet of quantitative results rather than a captured image — and those are often exactly what a de-identified dataset needs to keep. Where a rectangle applies to such a file, it masks the file instead of the rule that could not be resolved: the banner goes, the measurements stay, and the file is exported. The substitution is counted in the run's completion message and logged per file, because those images were masked by geometry measured elsewhere rather than by their own stated layout. A file with no rectangle applying to it has nothing to fall back on, and is reported as a failure rather than exported with its banner intact — unless it has been marked as needing no masking in the review window (Section 8.9), which is how an image that carries no patient information is exported untouched.")
	d.P("Drawing a rectangle instead of measuring one. Pick from image… beside Add region opens any DICOM file and shows it full size; drag across the image to mark an area, Undo last removes the most recent, and Apply replaces the profile's rectangles with what is on screen (Outside ultrasound region rows are left alone, having no geometry to draw). Rectangles snap to the image's own pixel grid, so what is stored is the area marked, to the nearest pixel, expressed as percentages that then apply to every image size in the study. The window also states what the file declares about itself — its size, its modality, and for ultrasound whether it carries a calibrated region, which tells you whether a rectangle is needed for that file at all.")
	d.P("Reviewing and masking a run. The Modification dialog's Pixel masking section has a Review masking… button, and for a study with burned-in annotation this is where the work is done. It reads the header of every selected file and presents them series by series, in acquisition order — for an ultrasound study that is clip by clip, each clip shown at its middle frame. Every control sits beneath the image, in the order the work is done: the slider scrubs the images of the current series, with < and > beside it stepping a single image; < Series and Series > step to another series (named beside them), and the row under those says which image is on screen. The arrow keys also step a single image and Ctrl with an arrow key a series, for review that needs to be precise rather than quick. Each image is shown with the areas that will be blanked drawn in black, resolved by the same code the export uses, so what is shown is what will happen. Files that cannot be read, or that hold no image, are counted in the window's caption rather than silently left out.")
	d.P("Two things keep a large run from having to be combed by hand. A counts line beside the image position tallies the whole run by outcome, in the same colours the filmstrip stripes use — how many images are masked, masked by fallback rectangles, marked as needing none, would fail the export, or are untouched — recomputed as regions are drawn and undone, so it always states what Use these regions would produce. And a Next failure button jumps straight to the next image that cannot be masked and would fail the export, in whatever series it sits, wrapping past the end of the run — the count on the button reaching zero is the sign the run exports clean. The button is the one flag failing images get in a series without a filmstrip, where there is no red stripe to spot.")
	d.P("A series that contains clips also gets the viewer's filmstrip, between the image and the slider: one thumbnail per image of the series, decoded in the background, with the current image outlined — click any thumbnail to jump straight to it, exactly as in the viewer. A coloured stripe along the bottom edge of each thumbnail says what this run's masking will do to that image, resolved by the export's own rules and updated as regions are drawn or undone: green means the image is masked; amber means it is masked by the profile's rectangles standing in for a calibrated ultrasound region it does not declare, and is worth a look; blue means it has been marked as needing no masking; red means it cannot be masked and would fail the export; no stripe means nothing applies and the image exports untouched. For an echo study this is the quick pass the window exists for — the amber and red cells are the analysis screens needing a hand-drawn rectangle or an exemption, visible at a glance instead of found by scrubbing.")
	d.P("Tick Draw rectangles to mark an area on the image in front of you: drag across it and the rectangle joins the regions this run will apply (dragging with the box unticked does nothing, and the note beneath the image says so). How far the rectangle reaches is set by Applies to beside it — the middle option reads Current chapter or Current series, whichever applies to the series being reviewed:")
	d.Table([]Row{
		{"Applies to", "Effect"},
		{"This image only", "The image on screen and no other. The default, and the right choice for an analysis or measurement screen: the next screen is laid out differently, and blanking the same area there would destroy report content the export exists to keep."},
		{"Current chapter", "Shown for a series with separate chapters to tell apart — the ones that get their own filmstrip, such as an ultrasound series mixing clips and stills. The rectangle reaches every image of this image's modality and pixel dimensions within the one chapter being reviewed, and nowhere else: a rectangle drawn on one clip is not a statement about a different view that happens to share its geometry."},
		{"Current series", "Shown for a series with no separate chapters (a plain single-frame slice stack, such as most CT or MR series). The rectangle reaches every image of this image's modality and pixel dimensions across the whole series — there a repeating layout is a statement about the acquisition as a whole — but never another series or the rest of the run. For ultrasound it also matches on whether the file states its own image region, because calibrated loops and analysis screens are masked by different means."},
		{"All images", "Every image in the run, whatever its modality or size. The same reach a rectangle defined in the profile editor has."},
	})
	d.P("Undo takes back the most recent thing added in this session, wherever it went; it never removes a region the profile arrived with. Needs no masking records that the image on screen (or its group, following the same Applies to setting) was reviewed and requires no mask — which is what lets an ultrasound image with no stated region be exported instead of failed. Step to the next image to see whether it is covered too: that loop, draw and check, is the point of the window. Use these regions applies everything marked to this run; Cancel discards it — asking first when the session has drawn regions or exemptions to lose, so a stray click cannot take minutes of review with it.")
	d.P("Regions marked here apply to this run only, like every other control in the Modification dialog — nothing is written back to the profile. Where the same layout recurs, for instance because a department's machines always print the same banner, define it once in the profile editor (Section 14.3) so every run starts with it in place.")
	d.P("Regions may also be set on a per-modality override, where they replace the profile's regions for files of that modality rather than adding to them — the layout of an ultrasound frame has nothing to do with the layout of a secondary capture, so there is nothing to combine.")
	d.P("Two consequences worth knowing before enabling masking. Because writing pixels requires them to be uncompressed, a compressed file is decompressed on export whenever masking applies to it — even when Output transfer syntax is As stored — and then re-encoded so the export stays compressed. When the file's own compression is lossless (JPEG 2000 Lossless or JPEG Lossless), the masked image is recompressed straight back into that same syntax. When it is lossy (JPEG Baseline, JPEG Extended or lossy JPEG 2000), the masked image is re-encoded to JPEG 2000 Lossless instead: re-entering the lossy format would degrade every pixel in the image a second time, while the lossless encode adds nothing beyond the decode masking already required — the transfer syntax changes, the image does not, and the file stays a fraction of its uncompressed size. In both cases the result is decoded again and verified bit-for-bit against the masked pixels before it is written; a file whose re-encode fails leaves as Explicit VR Little Endian. All three counts are reported in the run's completion message and the Activity Log. And because a mask that fails to apply is indistinguishable, in the finished export, from a profile that never asked for one, any file that cannot be masked is reported as a failure and left out of the export rather than written with the annotation intact.")
	d.P("Masked areas are filled with black as the image's own photometric interpretation defines it, so a redaction reads as a redaction: the maximum stored value on an inverted greyscale image, neutral chroma on a colour-difference image, and the darkest entry of the palette on a palette-colour image. The one format that cannot be masked directly is uncompressed chroma-subsampled ultrasound, whose samples are not stored one set per pixel; setting Output transfer syntax to either uncompressed option rewrites it in a form that masks normally, and the error says so.")
	d.P("Per-modality overrides — the editor lists each override with Edit/Delete buttons and an Add modality override… button. An override varies only what is genuinely modality-specific, so its editor — a window of its own, in front of the profile editor, which waits until it closes — offers the modality code, the set/remove/keep tag lists, Keep private tags, and Ignore SOP classes; on a file whose Modality matches, these layer on top of the profile. Keep tags exempts that modality from the profile's own Remove tags — the one place a Keep list exists, since in the profile itself a tag to keep is simply left out of Remove tags. Ignore SOP classes here adds to the profile's SOP class filter for that modality alone — the way to skip Secondary Capture for CT, MR, NM and PT while an ultrasound study's measurement screens, Secondary Capture too, stay for the mask review. Keep private tags cancels the profile's private-tag removal for that modality — it is meaningful only here, which is why the main editor has no such control. Everything else (birth date mask, date shift, remove private tags, remove overlay planes, graphic annotations, fix VR, output transfer syntax) is a profile-wide decision and is set once in the main editor.")
	d.P("Tag picker — the Choose… button beside Remove tags (and an override's Keep tags) opens the whole DICOM dictionary in its own window, as a tree of groups, each group opening to its tags with a checkbox. The window can be moved and resized, which is worth doing when working through a long list; the profile editor behind it is dimmed while it is open, because the picker takes a copy of the field's contents as it opens and anything typed into that field behind it would be overwritten on Apply. The search box matches on tag name, keyword or number (\"patient\", \"0010\", \"InstitutionName\" all work) and automatically opens the groups holding matches; Hide retired omits tags the standard has withdrawn. Apply writes the result back.")
	d.P("The field's current tags open already checked. Because a selection scattered through 5,000-odd tags would be invisible behind collapsed groups, a field that already has entries opens with Show selected only ticked, listing just those tags; clear that box to browse the full dictionary and add more. Every group header also carries its own tally — \"0010  Patient  (72, 3 selected)\" — so a collapsed group still shows that part of the selection is inside it. Unticking a tag in Show selected only leaves its row in place until the view is rebuilt, so a mis-click can be undone without searching for the tag again.")
	d.P("The Remove tags and Keep tags lists show every entry in one consistent form — a zero-padded four-digit group and element with the tag's name beside it, \"0008,0080  Institution Name\" — matching the tag picker. The name is shown for readability and is not stored; saving keeps the tag number alone.")
	d.P("Tags may be typed in any form — 8,80 and 0008,0080 are the same tag — and are stored in the padded form. Tags are compared as tags rather than as text, so how one was typed never changes what a profile does — an override's Keep tags cancel the profile's Remove tags however each was written.")
	d.P("A profile may name tags the application's DICOM dictionary does not list — the shipped base-deident profile names three. Those have no row to tick, so the counter reports them separately and they are written back exactly as they appear in the field.")
	d.P("One thing the picker deliberately does not do: checkboxes are on individual tags only, never on a group. The profile format has no group wildcard, so checking a group would expand into hundreds of separate entries — group 0018 alone holds 895 tags — and removing an entire group is nearly always wrong, since group 0028 carries Rows, Columns and Bits Allocated and group 0008 carries the SOP Instance UIDs. Bulk selection is offered only over an active search, where the scope has been stated.")
	d.P("Linking one set value to another. A set value written as a tag in square brackets — [0010,0010] — takes whatever this same profile sets that tag to. The shipped base-deident profile uses it to tie Patient ID to Patient Name: enter a new name in the Modification dialog and the ID follows it as you type, until you edit the ID directly, after which it is yours. Any field can reference any other this way, and several fields may reference the same one.")
	d.P("A reference only ever reads values this profile sets. It cannot read the value in the file being modified — that would copy the real patient name forward into whichever field referenced it, once per file and invisibly, which is the opposite of what a de-identification profile is for. References also do not chain: pointing at a field that is itself a reference is reported as an error rather than followed.")
	d.P("The verbose flag, and any other hand-authored setting without a control, is preserved unchanged so a dicomtool-authored profile survives a round-trip through the editor. Both editors list such values in an italic note rather than hiding them: in an override the note distinguishes settings the modification engine ignores inside a per-modality block from profile-wide options that a hand-authored block still applies.")
	d.P("Defaults:")
	d.Table([]Row{
		{"Setting", "Description"},
		{"Default output folder", "Where modification exports are written. When set, the Modification dialog uses it directly — no folder picker appears; the dialog's Change… button overrides it for a single run. When empty, the dialog asks on the first run and saves that choice here. Must be outside the download folder — modified files are never mixed into the local index."},
		{"Default export format", "The file type listed first in the View Tags Export Tags… save dialog, and the format used when the typed filename has no extension (Section 8.8)."},
	})
	d.P("NIfTI Conversion (Section 8.9):")
	d.Table([]Row{
		{"Setting", "Description"},
		{"Output folder", "Where NIfTI files are written, separate from the modification output folder. When set, Convert to NIfTI uses it directly; the window's Change… button overrides it for a single run. When empty, the window asks on the first run and saves that choice here. Must be outside the download folder."},
		{"Compression", "Whether NIfTI files are written compressed (.nii.gz, the default) or plain (.nii). The Convert to NIfTI window can choose either for one run."},
		{"Sidecar", "Whether a JSON sidecar of acquisition details is written beside each NIfTI file (the default) — never a name, ID, date or UID (Section 8.9). The Convert to NIfTI window can choose either for one run. A diffusion file's .bval and .bvec are written either way."},
	})
	d.P("Running a modification (Local Browse right-click > Modification > profile, or Modify Selected… > profile for just the selected series — Section 8.7) opens a confirmation window showing what the profile will do, with everything on it editable for that run alone. The window can be moved and resized, and its contents scroll, so a profile with a long list of set values or removed tags still shows its Modify… and Cancel buttons. The export is written to <output folder>\\<export folder name>, and the export folder name is entered here. Its default comes from the profile: base-deident names the export after the new patient name, so typing a name into the Patient Name set field fills the Patient ID and the export folder name with it as you type. A profile that names no export default falls back to a profile-name-plus-timestamp suggestion. Any of these fields stops following the moment it is edited directly, so a suggested value can simply be overtyped. The export folder name replaces the original patient folder — and, for a Study-level run, the study folder too — because a patient folder always identifies someone. Folders below it (the study folder on a Patient-level run, and every series folder) keep their original names, unless the profile deletes or replaces the value a name is built from — a removed Study Description, a replaced Series Description, a shifted Study Date — in which case just that folder is rebuilt from the new value, following the same naming the download folder itself uses. A file whose SOP Instance UID is remapped is renamed to match, so no original UID survives the export either.")
	d.P("The dialog's Options section shows the effective settings and lets any of them be changed for this run only — nothing typed there is written back to the profile. It presents the same controls in the same order as the profile editor's Options section, Output transfer syntax included, so an export can be converted (or left as stored) without editing the profile it came from. The three controls positioned differently are Zip export, Flat export and Include DICOMDIR, which sit in this dialog's Export section beside the output folder and export folder name they change.")
	d.P("Converting on export, rather than on retrieve. A transfer syntax can be required in two independent places, and they answer different questions. The server profile's Transfer syntax (Section 4.1) constrains what a retrieve is allowed to receive, and converts on the way in; the modification profile's Output transfer syntax converts on the way out, when files are exported. Setting the server profile to 'As stored' and the modification profile to an uncompressed syntax keeps the download folder in the archive's own encoding — the original bytes, retrieved once — and pays the conversion cost only for the files actually exported. A file that will not convert is then one reported failure in an export that otherwise completes, instead of an object dropped during a retrieve. The trade-off is that only the retrieve side can stop a PACS sending something the application cannot read at all (JPEG-LS, RLE, MPEG); with no requirement in the server profile, such files can reach the download folder, where they can be neither displayed nor converted on export.")
	d.P("The Pixel masking section lists the areas of the image this run will blank (Section 14.3.1), and its Review masking… button opens the images themselves to check that coverage and add to it. The section is always present, even for a profile that masks nothing: a study whose analysis screens carry a patient banner is exactly the case where the absence of masking is what needs to be noticed. A profile whose per-modality overrides carry their own regions says so beneath, since those replace the ones listed rather than adding to them.")
	d.P("The PHI check section, at the top of the window, looks for content the profile would leave untouched. As the window opens it reads the header of every file the run will export — in the background, so Modify… can be pressed at any time — skipping any file the profile's own filters would skip, and then lists what it found:")
	d.Bullet("Images that declare burned-in annotation (Burned In Annotation = YES) with no mask covering them")
	d.Bullet("Encapsulated documents (PDF, CDA or STL). The document travels inside the file as it arrived: no tag rule reads into it and no mask reaches it")
	d.Bullet("Ultrasound images with no mask. Ultrasound screens nearly always carry a banner with the patient's name")
	d.Bullet("Screen captures (Secondary Capture objects) and colour images filed under a modality that acquires greyscale — CT, MR, CR, DX, MG, NM, PT, XA, RF — with no mask. Dose pages, scanned forms, saved screens and 3D renders take this shape, and their text is part of the image")
	d.Bullet("Overlay planes, which can hold annotations, while Remove overlay planes is off")
	d.Bullet("Free-text and identifying fields that carry a value the profile neither removes nor replaces — the comment fields (Image, Patient, Study, Visit and Identifying Comments, Additional Patient History, Requested Procedure Comments, Imaging Service Request Comments, Comments on the Performed Procedure Step, report text, and the text of graphic annotations) and the demographics beyond name, ID and birth date (Other Patient IDs and Names, Patient's Birth Name, Patient's Mother's Birth Name, address, telephone and telecom details, Medical Record Locator, Admission ID). The finding names each field and how many files carry it")
	d.P("The text fields are the ones the DICOM standard's basic confidentiality profile removes. Patient Name, Patient ID and birth date are not checked, since every profile deals with them, and neither are study, series and protocol descriptions, which carry names too rarely to be worth flagging on every file. A field is found wherever it sits in the file, including inside request sequences, and a per-modality override's removals and keep list are applied just as the run applies them. A field the profile sets to a value of its own counts as dealt with, and so does one inside a sequence the profile removes, since removing a sequence removes everything in it. Annotation text counts as dealt with when Graphic annotations is set to anything but Keep.")
	d.P("An image counts as covered when a mask region blanks part of it or it has been marked as needing no masking in the review window. Each finding offers its remedy: Review the N flagged image(s) in masking… opens the review window on those images' series (regions drawn there apply to the whole run, as always); Leave these files out of this run drops the flagged documents from the export; Remove overlay planes ticks that option; Remove these fields in this run adds the flagged text fields to this run's removals, where they appear in the Tags removed list, except annotation text, for which it sets Graphic annotations to Keep shapes, remove text (removing the text alone would leave each text box without the value the standard requires of it); the profile itself is not changed. The list updates as masking is reviewed and options change. Modify… asks for a confirmation only while a file declares burned-in text or an embedded document is still included — those two are statements the files make about themselves; the other findings are advice. After the run, the completion summary states how many exported files still carried each kind, counted from the files as written, and the Activity Log names each one.")
	d.P("What the check cannot do. It reads headers, not pixels, so text burned into an ordinary greyscale image — a name on a scanned film, say — is invisible to it. It names the kinds of object where burned-in text and embedded documents are found in practice and whether the run deals with them; finding nothing is not proof an export is clean.")
	d.P("The run shows its progress in a window of its own, which can be moved out of the way while the main window waits. Cancel stops the run once the files in flight are finished; closing the window during a run asks first, then cancels and keeps the window open to show what was written. A run that ends with nothing to review closes its window by itself, and the Local Browse status line shows the summary: how many files were written, where, and how many the profile's filters skipped. Any run with something worth reading keeps the window open, showing the summary with a Close button: a cancelled run, one that wrote nothing, files re-encoded or decompressed so they could be masked, ultrasound files masked with the profile's rectangles, a birth date left inside a sequence, PHI check findings, or a DICOMDIR that could not be written.")
	d.P("If any file fails during a run, the progress window is replaced by a list of what failed and why — a file missing from an export is otherwise easy to miss, and a failed conversion means the export is incomplete. Up to twenty failures are listed by name; the Activity Log holds the full list. Every other file in the run is still exported.")
	d.P("Checking Zip export in the dialog (pre-checked when the profile's Zip export option is set) writes the run into a single compressed <output folder>\\<export folder name>.zip instead of a folder, with the same PHI-safe layout inside the archive. The archive is assembled as a hidden temporary file and renamed into place when the run finishes, so a cancelled run keeps the files completed before the cancel, while a run that writes nothing — or fails while finalizing the archive — leaves no zip behind. An existing zip of the same name is replaced after confirmation.")
	d.P("Checking Flat export (pre-checked when the profile's Flat export option is set) writes every file directly into the export root — or, with Zip export also checked, into the archive root — instead of the usual patient/study/series folders. Files are named after their SOP Instance UID rather than kept under their source name, since the folder a source name relied on for context and uniqueness no longer exists to disambiguate it; with Remap UIDs also on, that is the new UID, so no original UID appears anywhere in a flat export. This is the shape a CD/DVD-burning workflow or a database-free viewer typically expects, and it composes with Include DICOMDIR below — the index still lists every file correctly, just with a single-component path to each.")
	d.P("Checking Include DICOMDIR (pre-checked when the profile's Include DICOMDIR option is set) adds a DICOMDIR index to the export — a standard PS3.10 File-set directory listing every exported file's patient, study, series and instance, which lets a DICOM viewer or a CD/DVD-burning workflow browse the export without a database. It is built once the run finishes, from whichever files it actually wrote, so a cancelled or partially-failed run still gets an index of what it did write. With Zip export also checked, the index is written as a DICOMDIR entry inside the archive rather than a separate file. Unlike a failed conversion or a masking failure, a DICOMDIR that could not be written never marks the run as failed — the exported DICOM files themselves are unaffected — but the completion summary says so.")

	// 15. Status Bar
	d.H1("15  Status Bar")
	d.P("The status bar at the bottom of the window provides real-time feedback. A coloured LED indicator (gray / amber / green) precedes the status text.")
	d.Table([]Row{
		{"Situation", "Status bar text"},
		{"Application started, not connected", "`v1.27.0`"},
		{"Connecting to server", "`Connecting…`"},
		{"Connected", "`Connected: <AE>@<host>:<port>`"},
		{"Connection cancelled", "`Connection cancelled`"},
		{"Connection failed", "`Connection failed: <reason>`"},
		{"Disconnected", "`Disconnected`"},
		{"Query in progress", "`Querying…`"},
		{"Looking for a Series Description", "`Checking the series of <N> studies… <D> done, <M> match`"},
		{"Loading results into the tree", "`Loading results… <N>/<total>`"},
		{"Query complete", "`Query complete — <N> studies`"},
		{"Query complete, with a Study Description or Series Description entered", "`Query complete — <M> of <N> studies match`"},
		{"Query complete, but the PACS sends no descriptions to match", "`Query complete — no match among <N> studies: the server sent no study descriptions`, or `no series descriptions`"},
		{"Search for a Series Description could not check every study", "`Query incomplete — <M> of <N> studies match, <K> not checked: <reason>`"},
		{"Search for a Series Description cancelled", "`Query cancelled — <M> of <N> studies match, <K> not checked`"},
		{"Search for a Series Description declined (over 100 studies)", "`Query cancelled — <N> studies found, series not searched`"},
		{"Query cut short (some studies received)", "`Query incomplete — <N> studies, then: <reason>`"},
		{"Query error", "`Query error: <reason>`"},
		{"Retrieve starting", "`Starting retrieve of <N> studies…`"},
		{"Listing a study's series (Parallel transfers above 1)", "`Listing the series of <N> studies…`"},
		{"Retrieve in progress", "`Retrieving study <N>/<total>…`, or with Parallel transfers above 1 `Retrieving series <N>/<total> (up to <K> at once)…`"},
		{"File received", "`Received: <file path>`"},
		{"Retrieve complete", "`Retrieved <N> files successfully`"},
		{"Retrieve complete, objects skipped (required syntax)", "`Retrieved <N> files successfully — <M> unconvertible object(s) skipped, see Activity Log`"},
		{"Retrieve complete, objects undeliverable (required syntax)", "`Retrieved <N> files successfully — <M> not delivered by the server, see Activity Log`"},
		{"Finishing conversions (required syntax)", "`Converting <N> received file(s) to <syntax>…`"},
		{"Retrieve complete, converted files not saved (required syntax)", "`Retrieved <N> files successfully — <M> received file(s) could not be saved after conversion, see Activity Log`"},
		{"Retrieve failed — nothing deliverable in the required syntax", "`Retrieve failed — the server could not deliver any of <M> object(s) in <syntax>`"},
		{"Retrieve complete with warnings", "`Retrieved <N> files (<X>/<total> targets had errors — see log)`"},
		{"Retrieve cancelled", "`Retrieve cancelled`"},
		{"C-ECHO test passed", "`C-ECHO success`"},
		{"C-ECHO test failed", "`C-ECHO failed: <reason>`"},
	})
	d.P("The SCP status indicator row in the connection panel shows:")
	d.Table([]Row{
		{"Situation", "SCP indicator text"},
		{"Not connected", "SCP: not running"},
		{"SCP listening", "SCP: listening on 0.0.0.0:<port> (AE: <title>)"},
		{"SCP failed to start", "SCP: error — <reason>"},
	})

	// Appendix A
	d.PageBreak()
	d.H1("Appendix A  Application Settings")
	d.P("Application settings are persisted to `%USERPROFILE%\\.dicomqr\\settings.json`. This file is created automatically on first launch with the compiled-in defaults shown below.")
	d.Table3([]Row3{
		{"JSON key", "Default", "Description"},
		{"`darkTheme`", "`false`", "Colour theme. false = Light, true = Dark."},
		{"`fontName`", "`\"\"`", "System font for result tree rows. Empty = built-in font."},
		{"`localAETitle`", "`\"DICOMQR\"`", "The AE Title presented during DICOM associations."},
		{"`localSCPPort`", "`11112`", "TCP port for the embedded C-STORE listener."},
		{"`downloadDir`", "`\"\"`", "Absolute path of the download folder. Defaults to ~/DICOM Downloads."},
		{"`modifyOutputDir`", "`\"\"`", "Default output folder for modification exports, used directly by the Modification dialog. Must be outside the download folder. Empty = the dialog asks once and saves the choice here."},
		{"`niftiOutputDir`", "absent", "Default output folder for Convert to NIfTI, separate from modifyOutputDir. Must be outside the download folder. Absent = the window asks once and saves the choice here."},
		{"`niftiUncompressed`", "absent", "true writes NIfTI files as plain .nii by default rather than compressed .nii.gz. Absent = compressed."},
		{"`niftiNoSidecar`", "absent", "true leaves out the JSON sidecar by default. Absent = a sidecar is written beside each NIfTI file."},
		{"`modProfileOrder`", "absent", "The order of the modification profiles, by name, as set with the Up/Down buttons in Preferences. Absent = alphabetical. A profile it does not name is listed after the ones it does."},
		{"`windowPlacements`", "absent", "Where each kind of window other than the main one was last closed and how big it was (preferences, viewer, tag-viewer, …), in physical pixels. Absent = the window's default."},
		{"`prefListHeights`", "absent", "The height each Preferences profile list was dragged to (servers, tagProfiles, modProfiles). Absent = the default height."},
		{"`shippedProfilesSeen`", "absent", "Which version of each supplied profile the startup window last showed (a digest per profile). A supplied profile is offered at startup again only once a later version changes it."},
		{"`exportFormat`", "`\"csv\"`", "File type listed first in the View Tags Export Tags… save dialog (\"csv\" or \"json\"); also the format applied when the typed filename has no extension."},
		{"`viewerPath`", "`\"\"`", "Full path to an external DICOM viewer executable. Empty disables the Open in Viewer controls."},
		{"`selectionColor`", "`\"\"`", "Colour applied to selected tree rows (RRGGBBAA hex). Empty follows the theme primary colour."},
		{"`selectionBold`", "`true`", "Whether selected rows are drawn in bold."},
		{"`selectionItalic`", "`false`", "Whether selected rows are drawn in italic."},
		{"`windowWidth`", "`0`", "Saved window width in pixels. 0 uses the default; updated automatically on close."},
		{"`windowHeight`", "`0`", "Saved window height in pixels."},
		{"`retrieveStallTimeoutSec`", "`0`", "Abort a retrieve when no progress response and no received file arrives for this many seconds. 0 uses the default (120 s); -1 disables stall detection. Recovers from PACS servers whose C-MOVE agent hangs on non-image objects (SR/PR). Editable in Preferences > SCP & Network."},
		{"`uiTheme`", "`\"\"`", "Colour theme pack: empty (stock theme), `adwaita`, `catppuccin-latte`, `catppuccin-frappe`, `catppuccin-macchiato`, or `catppuccin-mocha`."},
		{"`italicPrivate`", "`true`", "Render private tags in italic in the View Tags window."},
		{"`malformedColor`", "`\"E54545FF\"`", "RRGGBBAA colour for tags whose value representation violates the standard."},
		{"`tagProfiles`", "PHI profile", "Array of tag-highlight profiles (name, colour, enabled, tag list) — see Section 14.2. Wire format matches dicomhdr."},
		{"`profiles`", "`[]`", "Array of saved server profile objects (see below)."},
	})
	d.P("Each entry in the `profiles` array:")
	d.Table([]Row{
		{"JSON key", "Description"},
		{"`name`", "Display name of the profile."},
		{"`remoteAETitle`", "AE Title of the PACS or MWL server."},
		{"`host`", "Hostname or IP address."},
		{"`port`", "TCP port."},
		{"`infoModel`", "`\"study\"`, `\"patient\"`, or `\"patient-study-only\"`."},
		{"`retrieveMethod`", "`\"MOVE\"`, `\"GET\"`, or `\"AUTO\"`. Omitting defaults to C-MOVE."},
		{"`connectTimeout`", "Connection timeout in seconds. 0 uses the default (10 s)."},
		{"`parallelTransfers`", "Retrieve associations to open to this server at once, 1–4. Omitted (or 0/1) means one at a time; values above 4 are treated as 4."},
		{"`transferSyntax`", "`\"\"` (as stored, default), `\"explicit-le\"`, or `\"implicit-le\"`. The non-empty values guarantee every retrieved file is stored in that syntax: negotiation offers it first plus the locally decodable syntaxes, files arriving in any other accepted syntax are converted on receipt, and objects that can be neither delivered nor converted are skipped and reported while the retrieve continues. Re-retrieves replace existing on-disk copies whose transfer syntax differs from the required one."},
		{"`ensureUncompressed`", "Obsolete (v1.7.0 only) and ignored: the local-decompression guarantee was replaced by strict single-syntax negotiation via `transferSyntax`."},
		{"`transferUncompressed`", "Deprecated (pre-v1.7). When true it is migrated on load to `transferSyntax: \"explicit-le\"`."},
	})
	d.P("The Annotations and Overlays toggles are stored in the application's Fyne preferences (not in settings.json) and persist automatically between sessions.")

	// Appendix B
	d.PageBreak()
	d.H1("Appendix B  PACS Configuration Notes")
	d.P("AE Title registration — The PACS must have a record of the local AE Title (default DICOMQR) associated with the workstation's IP address and SCP port. Look for \"Known Destinations\", \"Remote AE Configuration\", or similar.")
	d.P("C-MOVE destination — For file delivery the PACS must be configured to push files to the local SCP address. The workstation must be reachable at the IP and port shown in Help > Client info…")
	d.P("Windows Firewall — An inbound rule permitting TCP connections on the SCP port (default 11112) is required.")
	d.P("Information model — If queries return no results, try changing the Info model in the server profile. Some PACS require Study Root, others Patient Root. A small number of legacy systems require the Patient/Study Only model (patient-study-only).")
	d.P("Worklist server — The Modality Worklist SOP class is typically served by a RIS or dedicated MWL broker, not the PACS itself. Create a separate server profile pointing to that system and select it in the Worklist tab.")
	d.P("Compressed pixel data — the built-in viewer decodes JPEG Baseline, JPEG Lossless, and JPEG 2000. Downstream consumers that require `1.2.840.10008.1.2` / `1.2.840.10008.1.2.1` files should require an uncompressed transfer syntax in the server profile: every file on disk is then guaranteed to be in the selected syntax — sent that way by the PACS, or converted on receipt from JPEG Baseline/Extended, JPEG 2000, or the other uncompressed VR — and re-retrieves replace older copies stored in a different syntax. Objects stored in a format the receive path cannot convert (e.g. JPEG-LS, JPEG Lossless, RLE) are skipped and reported in the Activity Log while the rest of the study is retrieved; if nothing at all can be delivered in a negotiable syntax, an error dialog names the required syntax — switch back to 'As stored' and use the external viewer integration for such data.")
	d.P("IPv4 connectivity — dicomqr listens on an IPv4 socket only. Ensure the address shown in Help > Client info… is the correct IPv4 address on the same network as the PACS.")
	d.P("Retrieve stalls on non-image series — some PACS servers' C-MOVE agents fail while sending objects without pixel data (Structured Reports, Presentation States, encapsulated PDFs): the association stays open but no further data ever arrives. dicomqr detects this — if no progress response and no received file arrives for 120 seconds (configurable via the Retrieve stall timeout in Preferences > SCP & Network), the retrieve is aborted with an explanatory message rather than hanging forever. If a server does this repeatedly, set the profile's Retrieve method to C-GET or Auto — the same servers usually deliver non-image objects correctly over C-GET. For genuinely slow servers (e.g. tape archives), raise the timeout, or set it negative to disable stall detection.")

	// Appendix C
	d.PageBreak()
	d.H1("Appendix C  Credits and Acknowledgements")

	d.P("dicomqr is a human–AI collaboration. Credit is given by role, reflecting how the work was actually divided.")

	d.H2("Architecture & Design")
	d.P("Jeffrey Leal <jeffrey.leal@gmail.com>")
	d.P("https://github.com/jeffrey-leal")

	d.H2("Implementation")
	d.P("Claude by Anthropic (https://anthropic.com)")
	d.P("Application code and documentation")

	d.H2("DICOM Standard Reference")
	d.P("Protocol implementation follows the DICOM Standard published by NEMA:")
	d.P("DICOM PS3 (2024b) — https://dicom.nema.org/medical/dicom/current")
	d.P("Sections referenced:")
	d.Bullet("PS3.4 — Service Class Specifications (Query/Retrieve C.4; Modality Worklist K.4; Storage B.5)")
	d.Bullet("PS3.7 — Message Exchange (DIMSE-C services: C-ECHO, C-FIND, C-MOVE, C-GET, C-STORE)")
	d.Bullet("PS3.8 — Network Communication / DICOM Upper Layer Protocol")

	d.H2("Open-Source Libraries")
	d.Table4([]Row4{
		{"Library", "Author / Maintainer", "Licence", "Purpose"},
		{"fyne.io/fyne/v2 v2.7.3", "Fyne.io contributors", "BSD 3-Clause", "GUI framework"},
		{"algm/go-netdicom v0.1.0", "Alan Griffin (fork of grailbio)", "BSD 3-Clause", "DICOM networking (C-ECHO, C-FIND, C-MOVE, C-GET, C-STORE SCP/SCU, Worklist)"},
		{"grailbio/go-netdicom", "Yasushi Saito / GRAIL Inc.", "BSD 3-Clause", "Original DICOM networking library (base of go-netdicom fork)"},
		{"grailbio/go-dicom", "GRAIL Inc.", "Apache 2.0", "DICOM dataset encoding / file header writing"},
		{"suyashkumar/dicom v1.1.0", "Suyash Kumar", "MIT", "DICOM file parsing, image rendering, annotation extraction"},
		{"sqweek/dialog", "sqweek", "ISC", "Native Windows file/folder picker dialogs"},
	})
	d.Space()
	d.P("A vendored copy of `algm/go-netdicom` is included under `thirdparty/go-netdicom` with its original BSD 3-Clause licence intact.")
}

// ── main ──────────────────────────────────────────────────────────────────────

func main() {
	// Generate Markdown.
	md := &MDDoc{}
	buildContent(md)
	mdOut := "dicomqr-user-manual.md"
	if err := os.WriteFile(mdOut, []byte(md.b.String()), 0o644); err != nil {
		panic(err)
	}
	fmt.Println("written:", mdOut)

	// Generate DOCX. Load the cover logo first so its display dimensions are
	// known when buildContent emits the cover image paragraph.
	const logoPath = "DICOM App Icon.png"
	logoBytes, err := os.ReadFile(logoPath)
	if err != nil {
		panic(fmt.Sprintf("reading cover logo %q: %v (required build asset)", logoPath, err))
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(logoBytes))
	if err != nil {
		panic(fmt.Sprintf("decoding cover logo %q: %v", logoPath, err))
	}
	const emuPerInch = 914400
	logoCX := int(2.0 * emuPerInch) // 2 in display width
	logoCY := logoCX * cfg.Height / cfg.Width

	d := &Doc{logoCX: logoCX, logoCY: logoCY, hasLogo: true}
	buildContent(d)

	docXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document ` +
		`xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
		`xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" ` +
		`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
		`xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture">` +
		`<w:body>` +
		d.b.String() +
		`<w:sectPr>` +
		`<w:headerReference w:type="default" r:id="rId4"/>` +
		`<w:footerReference w:type="default" r:id="rId5"/>` +
		`<w:pgSz w:w="12240" w:h="15840"/>` +
		`<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"` +
		` w:header="720" w:footer="720" w:gutter="0"/>` +
		`<w:pgNumType w:start="1"/>` +
		`</w:sectPr>` +
		`</w:body></w:document>`

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string) {
		f, err := zw.Create(name)
		if err != nil {
			panic(err)
		}
		if _, err := fmt.Fprint(f, content); err != nil {
			panic(err)
		}
	}
	addBytes := func(name string, content []byte) {
		f, err := zw.Create(name)
		if err != nil {
			panic(err)
		}
		if _, err := f.Write(content); err != nil {
			panic(err)
		}
	}
	add("[Content_Types].xml", contentTypes)
	add("_rels/.rels", rootRels)
	add("word/_rels/document.xml.rels", wordRels)
	add("word/document.xml", docXML)
	add("word/styles.xml", stylesXML)
	add("word/numbering.xml", numbering)
	add("word/settings.xml", settings)
	add("word/header1.xml", header1)
	add("word/footer1.xml", footer1)
	add("docProps/core.xml", coreProps)
	addBytes("word/media/image1.png", logoBytes)
	if err := zw.Close(); err != nil {
		panic(err)
	}
	docxOut := "dicomqr-user-manual.docx"
	if err := os.WriteFile(docxOut, buf.Bytes(), 0o644); err != nil {
		panic(err)
	}
	fmt.Println("written:", docxOut)
}
