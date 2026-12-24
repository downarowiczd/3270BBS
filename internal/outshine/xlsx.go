package outshine

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxFile  = 8 << 20
	maxPart  = 8 << 20
	maxParts = 24 << 20 // all parts read of one file
	mainNS   = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	relNS    = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	xmlHead  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
)

// newerNames are the functions that a file must name with _xlfn. in front.
var newerNames = map[string]bool{"CONCAT": true, "DAYS": true, "FORECAST.LINEAR": true, "MODE.SNGL": true,
	"PERCENTILE.INC": true, "QUARTILE.INC": true, "RANK.EQ": true, "STDEV.P": true, "STDEV.S": true,
	"VAR.P": true, "VAR.S": true}

func formulaForFile(s string) string {
	s = rewrite(s, func(t token) string {
		if t.call && newerNames[t.text] {
			return "_xlfn." + t.text
		}
		return s[t.pos:t.end]
	})
	return strings.TrimPrefix(s, "=")
}

func formulaFromFile(s string) string {
	for _, p := range []string{"_xlfn.", "_XLFN.", "_xlws.", "_XLWS."} {
		s = strings.ReplaceAll(s, p, "")
	}
	return "=" + strings.TrimPrefix(s, "=")
}

// escape makes text safe for XML and leaves out what XML can't hold.
func escape(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' && r != '\r' || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)))
	return b.String()
}

// code is the format code of a format in a file, or the number of a format
// that every program knows.
func (f Format) code() (id int, code string) {
	dec := ""
	if f.Dec > 0 {
		dec = "." + strings.Repeat("0", int(f.Dec))
	}
	switch f.Kind {
	case FmtFixed:
		return 0, "0" + dec
	case FmtComma:
		return 0, "#,##0" + dec
	case FmtPct:
		return 0, "0" + dec + "%"
	case FmtCur:
		return 0, `"$"#,##0` + dec
	case FmtDate:
		return 14, ""
	case FmtDateTime:
		return 22, ""
	case FmtISO:
		return 0, "yyyy-mm-dd"
	case FmtTime:
		return 0, "hh:mm:ss"
	}
	return 0, ""
}

// Bytes is the sheet as an .xlsx file. owner is the user's number.
func (s *Sheet) Bytes(owner int64) ([]byte, error) {
	var (
		body, shared, fonts, formats, xfs strings.Builder
		sharedAt                          = map[string]int{}
		styleAt                           = map[Format]int{{}: 0}
		fontAt                            = map[Color]int{0: 0}
		formatAt                          = map[string]int{}
		texts                             int
	)
	style := func(f Format) string {
		if f == (Format{}) {
			return ""
		}
		n, ok := styleAt[f]
		if !ok {
			n = len(styleAt)
			styleAt[f] = n
			extra := ""
			id, code := f.code()
			if code != "" {
				if id, ok = formatAt[code]; !ok {
					id = 164 + len(formatAt)
					formatAt[code] = id
					fmt.Fprintf(&formats, `<numFmt numFmtId="%d" formatCode="%s"/>`, id, escape(code))
				}
			}
			if id != 0 {
				extra = ` applyNumberFormat="1"`
			}
			font, ok := fontAt[f.Color]
			if !ok {
				font = len(fontAt)
				fontAt[f.Color] = font
				fmt.Fprintf(&fonts, `<font><sz val="11"/><color rgb="FF%06X"/><name val="Calibri"/></font>`, colorRGB[f.Color])
			}
			if font != 0 {
				extra += ` applyFont="1"`
			}
			fmt.Fprintf(&xfs, `<xf numFmtId="%d" fontId="%d" fillId="0" borderId="0" xfId="0"%s/>`, id, font, extra)
		}
		return fmt.Sprintf(` s="%d"`, n)
	}
	row := -1
	for _, k := range s.sorted() {
		c := s.cells[k]
		_, w := k.cell()
		if w != row {
			if row >= 0 {
				body.WriteString("</row>")
			}
			fmt.Fprintf(&body, `<row r="%d">`, w+1)
			row = w
		}
		name, st, v := k.String(), style(c.Format), c.value
		if c.formula != nil {
			f := escape(formulaForFile(c.Raw))
			switch v.Kind {
			case Number:
				fmt.Fprintf(&body, `<c r="%s"%s><f>%s</f><v>%s</v></c>`, name, st, f, number(v.Num))
			case Text:
				fmt.Fprintf(&body, `<c r="%s"%s t="str"><f>%s</f><v>%s</v></c>`, name, st, f, escape(v.Str))
			case Logical:
				fmt.Fprintf(&body, `<c r="%s"%s t="b"><f>%s</f><v>%d</v></c>`, name, st, f, boolInt(v.Bool))
			case Failed:
				if v.Err == ErrCirc { // Excel shows 0 for these
					fmt.Fprintf(&body, `<c r="%s"%s><f>%s</f><v>0</v></c>`, name, st, f)
				} else {
					fmt.Fprintf(&body, `<c r="%s"%s t="e"><f>%s</f><v>%s</v></c>`, name, st, f, v.Err)
				}
			}
			continue
		}
		switch v.Kind {
		case Blank:
			fmt.Fprintf(&body, `<c r="%s"%s/>`, name, st)
		case Number:
			fmt.Fprintf(&body, `<c r="%s"%s><v>%s</v></c>`, name, st, number(v.Num))
		case Logical:
			fmt.Fprintf(&body, `<c r="%s"%s t="b"><v>%d</v></c>`, name, st, boolInt(v.Bool))
		case Failed:
			fmt.Fprintf(&body, `<c r="%s"%s t="e"><v>%s</v></c>`, name, st, v.Err)
		case Text:
			n, ok := sharedAt[v.Str]
			if !ok {
				n = len(sharedAt)
				sharedAt[v.Str] = n
				space := ""
				if strings.TrimSpace(v.Str) != v.Str {
					space = ` xml:space="preserve"`
				}
				fmt.Fprintf(&shared, `<si><t%s>%s</t></si>`, space, escape(v.Str))
			}
			texts++
			fmt.Fprintf(&body, `<c r="%s"%s t="s"><v>%d</v></c>`, name, st, n)
		}
	}
	if row >= 0 {
		body.WriteString("</row>")
	}
	var sheet strings.Builder
	sheet.WriteString(xmlHead + `<worksheet xmlns="` + mainNS + `" xmlns:r="` + relNS + `">`)
	used, _ := s.Used()
	fmt.Fprintf(&sheet, `<dimension ref="%s"/><sheetViews><sheetView workbookViewId="0"/></sheetViews>`, used)
	fmt.Fprintf(&sheet, `<sheetFormatPr defaultColWidth="%d" defaultRowHeight="15"/>`, DefaultWidth)
	cols := ""
	for c, w := range s.widths {
		if w > 0 && w != DefaultWidth {
			cols += fmt.Sprintf(`<col min="%d" max="%d" width="%d" customWidth="1"/>`, c+1, c+1, w)
		}
	}
	if cols != "" {
		sheet.WriteString("<cols>" + cols + "</cols>")
	}
	sheet.WriteString("<sheetData>" + body.String() + "</sheetData></worksheet>")

	var styles strings.Builder
	styles.WriteString(xmlHead + `<styleSheet xmlns="` + mainNS + `">`)
	if len(formatAt) > 0 {
		fmt.Fprintf(&styles, `<numFmts count="%d">%s</numFmts>`, len(formatAt), formats.String())
	}
	fmt.Fprintf(&styles, `<fonts count="%d"><font><sz val="11"/><name val="Calibri"/></font>%s</fonts>`, len(fontAt), fonts.String())
	styles.WriteString(`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>`)
	fmt.Fprintf(&styles, `<cellXfs count="%d"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>%s</cellXfs>`, len(styleAt), xfs.String())
	styles.WriteString(`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`)

	name := s.Name
	if name == "" {
		name = "Sheet1"
	}
	const (
		types  = "application/vnd.openxmlformats-officedocument.spreadsheetml."
		pkg    = "application/vnd.openxmlformats-package."
		pkgRel = "http://schemas.openxmlformats.org/package/2006/relationships"
	)
	parts := []struct{ name, text string }{
		{"[Content_Types].xml", xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="` + pkg + `relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="` + types + `sheet.main+xml"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="` + types + `worksheet+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="` + types + `styles+xml"/>` +
			`<Override PartName="/xl/sharedStrings.xml" ContentType="` + types + `sharedStrings+xml"/>` +
			`<Override PartName="/docProps/custom.xml" ContentType="application/vnd.openxmlformats-officedocument.custom-properties+xml"/></Types>`},
		{"_rels/.rels", xmlHead + `<Relationships xmlns="` + pkgRel + `">` +
			`<Relationship Id="rId1" Type="` + relNS + `/officeDocument" Target="xl/workbook.xml"/>` +
			`<Relationship Id="rId2" Type="` + relNS + `/custom-properties" Target="docProps/custom.xml"/></Relationships>`},
		{"docProps/custom.xml", xmlHead + `<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/custom-properties" ` +
			`xmlns:vt="http://schemas.openxmlformats.org/officeDocument/2006/docPropsVTypes">` +
			`<property fmtid="{D5CDD505-2E9C-101B-9397-08002B2CF9AE}" pid="2" name="OutshineOwnerID">` +
			`<vt:lpwstr>` + strconv.FormatInt(owner, 10) + `</vt:lpwstr></property></Properties>`},
		{"xl/workbook.xml", xmlHead + `<workbook xmlns="` + mainNS + `" xmlns:r="` + relNS + `"><workbookPr/>` +
			`<bookViews><workbookView/></bookViews><sheets><sheet name="` + escape(name) + `" sheetId="1" r:id="rId1"/></sheets>` +
			`<calcPr calcId="191029" fullCalcOnLoad="1"/></workbook>`},
		{"xl/_rels/workbook.xml.rels", xmlHead + `<Relationships xmlns="` + pkgRel + `">` +
			`<Relationship Id="rId1" Type="` + relNS + `/worksheet" Target="worksheets/sheet1.xml"/>` +
			`<Relationship Id="rId2" Type="` + relNS + `/styles" Target="styles.xml"/>` +
			`<Relationship Id="rId3" Type="` + relNS + `/sharedStrings" Target="sharedStrings.xml"/></Relationships>`},
		{"xl/worksheets/sheet1.xml", sheet.String()},
		{"xl/styles.xml", styles.String()},
		{"xl/sharedStrings.xml", xmlHead + fmt.Sprintf(`<sst xmlns="%s" count="%d" uniqueCount="%d">`, mainNS, texts, len(sharedAt)) +
			shared.String() + `</sst>`},
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, p := range parts {
		if len(p.text) > maxPart {
			return nil, errors.New("the sheet is too large to save as .xlsx (over 8 MB of data)")
		}
		w, err := z.Create(p.name)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(w, p.text); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func number(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

// book reads the parts of an .xlsx file.
type book struct {
	files map[string]*zip.File
	total int
}

func openBook(b []byte) (*book, error) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, errors.New("not an .xlsx (zip) file")
	}
	if len(z.File) > 1000 {
		return nil, errors.New("too many parts in the file")
	}
	k := &book{files: map[string]*zip.File{}}
	for _, f := range z.File {
		k.files[strings.TrimPrefix(f.Name, "/")] = f
	}
	return k, nil
}

// part gives a part's contents, or nil when the file has no such part.
func (k *book) part(name string) ([]byte, error) {
	f := k.files[name]
	if f == nil {
		return nil, nil
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxPart+1))
	if err != nil {
		return nil, err
	}
	if k.total += len(b); len(b) > maxPart || k.total > maxParts {
		return nil, errors.New("the file is too large")
	}
	return b, nil
}

type xmlRels struct {
	List []struct {
		ID     string `xml:"Id,attr"`
		Type   string `xml:"Type,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

// ownerOf reads whose sheet a file is; 0 when it doesn't say.
func ownerOf(b []byte) int64 {
	k, err := openBook(b)
	if err != nil {
		return 0
	}
	p, err := k.part("docProps/custom.xml")
	if err != nil || p == nil {
		return 0
	}
	var props struct {
		List []struct {
			Name string `xml:"name,attr"`
			Text string `xml:"lpwstr"`
		} `xml:"property"`
	}
	if xml.Unmarshal(p, &props) != nil {
		return 0
	}
	for _, x := range props.List {
		if x.Name == "OutshineOwnerID" {
			n, _ := strconv.ParseInt(strings.TrimSpace(x.Text), 10, 64)
			return n
		}
	}
	return 0
}

type richText struct {
	T []string `xml:"t"`
	R []struct {
		T string `xml:"t"`
	} `xml:"r"`
}

func (r richText) String() string {
	s := strings.Join(r.T, "")
	for _, x := range r.R {
		s += x.T
	}
	return s
}

// styles reads the formats of a file, by the numbers that cells name.
func (k *book) styles(name string) ([]Format, error) {
	b, err := k.part(name)
	if b == nil || err != nil {
		return nil, err
	}
	var x struct {
		Formats []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Fonts []struct {
			Color *struct {
				RGB     string `xml:"rgb,attr"`
				Indexed string `xml:"indexed,attr"`
			} `xml:"color"`
		} `xml:"fonts>font"`
		XFs []struct {
			Format int `xml:"numFmtId,attr"`
			Font   int `xml:"fontId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if xml.Unmarshal(b, &x) != nil {
		return nil, errors.New("bad styles XML")
	}
	codes := map[int]string{}
	for _, f := range x.Formats {
		codes[f.ID] = f.Code
	}
	var out []Format
	for _, c := range x.XFs {
		var f Format
		if code, ok := codes[c.Format]; ok {
			f = formatOf(code)
		} else {
			f = builtin(c.Format)
		}
		if c.Font > 0 && c.Font < len(x.Fonts) {
			if col := x.Fonts[c.Font].Color; col != nil {
				f.Color = fontColor(col.RGB, col.Indexed)
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// builtin are the formats that files name by number only.
func builtin(id int) Format {
	switch id {
	case 1:
		return Format{Kind: FmtFixed}
	case 2:
		return Format{Kind: FmtFixed, Dec: 2}
	case 3, 37, 38:
		return Format{Kind: FmtComma}
	case 4, 39, 40:
		return Format{Kind: FmtComma, Dec: 2}
	case 5, 6:
		return Format{Kind: FmtCur}
	case 7, 8:
		return Format{Kind: FmtCur, Dec: 2}
	case 9:
		return Format{Kind: FmtPct}
	case 10:
		return Format{Kind: FmtPct, Dec: 2}
	case 14, 15, 16, 17:
		return Format{Kind: FmtDate}
	case 18, 19, 20, 21, 45, 46, 47:
		return Format{Kind: FmtTime}
	case 22:
		return Format{Kind: FmtDateTime}
	}
	return Format{}
}

// formatOf finds the nearest of Outshine's formats for a format code.
func formatOf(code string) Format {
	if strings.EqualFold(code, "General") || code == "" || code == "@" {
		return Format{}
	}
	if strings.EqualFold(code, "yyyy-mm-dd") {
		return Format{Kind: FmtISO}
	}
	sec := sections(code)[0]
	money := strings.Contains(sec, "$") || strings.Contains(sec, "€") || strings.Contains(sec, "£")
	ps := pieces(sec)
	date, clock := false, false
	dec, point, digits, comma, pct := 0, false, false, false, false
	for _, p := range ps {
		if p.lit {
			continue
		}
		switch strings.ToLower(p.text) {
		case "y", "d":
			date = true
		case "h", "s":
			clock = true
		case ".":
			point = true
		case "0", "#", "?":
			digits = true
			if point {
				dec++
			}
		case ",":
			comma = true
		case "%":
			pct = true
		}
	}
	f := Format{Dec: uint8(min(dec, maxDecimals))}
	switch {
	case date && clock:
		return Format{Kind: FmtDateTime}
	case date:
		return Format{Kind: FmtDate}
	case clock:
		return Format{Kind: FmtTime}
	case !digits:
		return Format{}
	case pct:
		f.Kind = FmtPct
	case money:
		f.Kind = FmtCur
	case comma:
		f.Kind = FmtComma
	default:
		f.Kind = FmtFixed
	}
	return f
}

var indexedRGB = [...]int{0, 0xFFFFFF, 0xFF0000, 0x00FF00, 0x0000FF, 0xFFFF00, 0xFF00FF, 0x00FFFF}

// fontColor is the terminal's colour nearest to a font's; black is none.
func fontColor(rgb, indexed string) Color {
	n := 0
	if indexed != "" {
		i, err := strconv.Atoi(indexed)
		if err != nil || i < 0 || i >= 2*len(indexedRGB) {
			return 0
		}
		n = indexedRGB[i%len(indexedRGB)]
	} else {
		v, err := strconv.ParseUint(rgb, 16, 32)
		if err != nil {
			return 0
		}
		n = int(v & 0xFFFFFF)
	}
	r, g, b := n>>16, n>>8&255, n&255
	if max(r, g, b) < 64 {
		return 0
	}
	best, near := Color(0), math.MaxInt
	for i := 1; i < len(colorRGB); i++ {
		c := colorRGB[i]
		dr, dg, db := r-c>>16, g-c>>8&255, b-c&255
		if d := dr*dr + dg*dg + db*db; d < near {
			best, near = Color(i), d
		}
	}
	return best
}

type xmlCell struct {
	Ref   string `xml:"r,attr"`
	Style int    `xml:"s,attr"`
	Type  string `xml:"t,attr"`
	F     *struct {
		Type string `xml:"t,attr"`
		SI   string `xml:"si,attr"`
		Text string `xml:",chardata"`
	} `xml:"f"`
	V  *string   `xml:"v"`
	IS *richText `xml:"is"`
}

// Read builds a sheet from the first worksheet of an .xlsx file. note says
// what had to be left out.
func (s *Sheet) Read(b []byte) (note string, err error) {
	if len(b) > maxFile {
		return "", errors.New("the file is too large")
	}
	k, err := openBook(b)
	if err != nil {
		return "", err
	}
	sheet, strs, styles := "xl/worksheets/sheet1.xml", "xl/sharedStrings.xml", "xl/styles.xml"
	if p, err := k.part("xl/_rels/workbook.xml.rels"); err != nil {
		return "", err
	} else if p != nil {
		var rels xmlRels
		if xml.Unmarshal(p, &rels) != nil {
			return "", errors.New("bad relationships XML")
		}
		first := ""
		if w, _ := k.part("xl/workbook.xml"); w != nil {
			var wb struct {
				Sheets []struct {
					ID string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
				} `xml:"sheets>sheet"`
			}
			if xml.Unmarshal(w, &wb) == nil && len(wb.Sheets) > 0 {
				first = wb.Sheets[0].ID
			}
		}
		for _, r := range rels.List {
			target := strings.TrimPrefix(r.Target, "/")
			if target == r.Target {
				target = path.Join("xl", target)
			}
			switch {
			case r.ID == first && strings.HasSuffix(r.Type, "/worksheet"):
				sheet = target
			case strings.HasSuffix(r.Type, "/sharedStrings"):
				strs = target
			case strings.HasSuffix(r.Type, "/styles"):
				styles = target
			}
		}
	}
	var texts []string
	if p, err := k.part(strs); err != nil {
		return "", err
	} else if p != nil {
		var sst struct {
			SI []richText `xml:"si"`
		}
		if xml.Unmarshal(p, &sst) != nil {
			return "", errors.New("bad shared strings XML")
		}
		for _, x := range sst.SI {
			texts = append(texts, x.String())
		}
	}
	formats, err := k.styles(styles)
	if err != nil {
		return "", err
	}
	p, err := k.part(sheet)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "", errors.New("the file has no worksheet")
	}
	return s.readCells(p, texts, formats)
}

func (s *Sheet) readCells(p []byte, texts []string, formats []Format) (string, error) {
	type shared struct {
		text string
		ref  Ref
	}
	formulas := map[string]shared{}
	skipped, full, cut := 0, false, false
	size := 0
	dec := xml.NewDecoder(bytes.NewReader(p))
	for {
		t, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", errors.New("bad worksheet XML")
		}
		el, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		switch el.Name.Local {
		case "col":
			var c struct {
				Min   int     `xml:"min,attr"`
				Max   int     `xml:"max,attr"`
				Width float64 `xml:"width,attr"`
			}
			if dec.DecodeElement(&c, &el) != nil {
				return "", errors.New("bad worksheet XML")
			}
			if w := int(math.Round(c.Width)); w > 0 {
				for i := max(c.Min, 1); i <= min(c.Max, Cols); i++ {
					s.widths[i-1] = uint8(min(w, MaxWidth))
				}
			}
		case "c":
			var c xmlCell
			if dec.DecodeElement(&c, &el) != nil {
				return "", errors.New("bad worksheet XML")
			}
			ref, ok := ParseRef(c.Ref)
			if !ok {
				skipped++
				continue
			}
			x := &Cell{}
			if c.Style > 0 && c.Style < len(formats) {
				x.Format = formats[c.Style]
			}
			if c.F != nil {
				f := c.F.Text
				if c.F.Type == "shared" {
					if f != "" {
						formulas[c.F.SI] = shared{f, ref}
					} else if m, ok := formulas[c.F.SI]; ok {
						f = strings.TrimPrefix(shiftFormula(formulaFromFile(m.text), ref.Col-m.ref.Col, ref.Row-m.ref.Row), "=")
					}
				}
				if f != "" {
					raw := formulaFromFile(f)
					if n, err := parseFormula(raw); err == nil {
						x.Raw, x.formula = normalize(raw), n
					}
				}
			}
			if x.formula == nil {
				if !c.constant(x, texts, &cut) {
					skipped++
					continue
				}
				x.value = x.konst
				if x.Raw = rawOf(x.konst, x.Format, s.Order); x.konst.Kind == Blank && x.Format == (Format{}) {
					continue
				}
			}
			if size += len(x.Raw); len(s.cells) >= maxCells || size > maxTextBytes {
				full = true
				continue
			}
			s.cells[key(ref.Col, ref.Row)] = x
		}
	}
	var notes []string
	if skipped > 0 {
		notes = append(notes, fmt.Sprintf("%d cell(s) outside A1:IV999 or unreadable skipped", skipped))
	}
	if full {
		notes = append(notes, "sheet limit reached, rest not loaded")
	}
	if cut {
		notes = append(notes, "long texts cut")
	}
	s.keys = nil
	return strings.Join(notes, "; "), s.Recalc()
}

// constant takes the value of a cell without a formula.
func (c *xmlCell) constant(x *Cell, texts []string, cut *bool) bool {
	v := ""
	if c.V != nil {
		v = *c.V
	}
	text := func(s string) bool {
		if r := []rune(s); len(r) > maxEntry-1 {
			s, *cut = string(r[:maxEntry-1]), true
		}
		x.konst = Value{Kind: Text, Str: s}
		return true
	}
	switch c.Type {
	case "s":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 || n >= len(texts) {
			return false
		}
		return text(texts[n])
	case "inlineStr":
		if c.IS == nil {
			return false
		}
		return text(c.IS.String())
	case "str":
		return text(v)
	case "b":
		x.konst = boolValue(strings.TrimSpace(v) == "1" || strings.EqualFold(strings.TrimSpace(v), "true"))
		return true
	case "e":
		e, ok := parseErr(strings.TrimSpace(v))
		x.konst = errValue(e)
		return ok
	}
	if strings.TrimSpace(v) == "" {
		return true
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return false
	}
	x.konst = numValue(f)
	return true
}
