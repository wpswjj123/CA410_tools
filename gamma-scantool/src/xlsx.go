package main

// 极简 XLSX 写入器：只用标准库 archive/zip，生成单工作表、内联字符串的表格。
// 不引入外部依赖，避免打包体积和版本问题。

import (
	"archive/zip"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	colSheetName = "Sheet1"
)

func xmlEsc(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}

// colName 0->A, 25->Z, 26->AA
func colName(i int) string {
	if i < 26 {
		return string(rune('A' + i))
	}
	return colName(i/26-1) + string(rune('A'+i%26))
}

// Cell 一个单元格：数值或文本
type Cell struct {
	IsNum bool
	Num   float64
	Text  string
}

func NumCell(v float64) Cell { return Cell{IsNum: true, Num: v} }
func TxtCell(s string) Cell  { return Cell{Text: s} }

// ErrCell：解析失败时写 "error"
func ErrCell() Cell { return Cell{Text: "error"} }

type XlsxSheet struct {
	Headers []string
	Rows    [][]Cell
}

func (sh *XlsxSheet) sheetXML() string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	b.WriteString(`<sheetData>`)

	rownum := 0
	if len(sh.Headers) > 0 {
		rownum++
		b.WriteString(fmt.Sprintf(`<row r="%d">`, rownum))
		for c, h := range sh.Headers {
			b.WriteString(fmt.Sprintf(
				`<c r="%s%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`,
				colName(c), rownum, xmlEsc(h)))
		}
		b.WriteString(`</row>`)
	}
	for _, row := range sh.Rows {
		rownum++
		b.WriteString(fmt.Sprintf(`<row r="%d">`, rownum))
		for c, cell := range row {
			ref := fmt.Sprintf("%s%d", colName(c), rownum)
			if cell.IsNum {
				b.WriteString(fmt.Sprintf(`<c r="%s"><v>%s</v></c>`,
					ref, strconv.FormatFloat(cell.Num, 'f', -1, 64)))
			} else if cell.Text == "" {
				b.WriteString(fmt.Sprintf(`<c r="%s"/>`, ref))
			} else {
				b.WriteString(fmt.Sprintf(
					`<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`,
					ref, xmlEsc(cell.Text)))
			}
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}

const (
	ctXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>
</Types>`

	relsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>`

	workbookXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<sheets><sheet name="%s" sheetId="1" r:id="rId1"/></sheets>
</workbook>`

	workbookRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
</Relationships>`

	stylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
<fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts>
<fills count="1"><fill><patternFill patternType="none"/></fill></fills>
<borders count="1"><border/></borders>
<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>
<cellXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/></cellXfs>
</styleSheet>`
)

// WriteXlsx 把 sheet 落盘
func WriteXlsx(path string, sh *XlsxSheet) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	add := func(name, body string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(body))
		return err
	}

	if err := add("[Content_Types].xml", ctXML); err != nil {
		return err
	}
	if err := add("_rels/.rels", relsXML); err != nil {
		return err
	}
	if err := add("xl/workbook.xml", fmt.Sprintf(workbookXML, xmlEsc(colSheetName))); err != nil {
		return err
	}
	if err := add("xl/_rels/workbook.xml.rels", workbookRelsXML); err != nil {
		return err
	}
	if err := add("xl/styles.xml", stylesXML); err != nil {
		return err
	}
	if err := add("xl/worksheets/sheet1.xml", sh.sheetXML()); err != nil {
		return err
	}
	return zw.Close()
}

// WriteCsv 备选导出（UTF-8 BOM，Excel 直接双击不乱码）
func WriteCsv(path string, sh *XlsxSheet) error {
	var b strings.Builder
	b.WriteString("\ufeff")
	if len(sh.Headers) > 0 {
		b.WriteString(strings.Join(sh.Headers, ","))
		b.WriteString("\r\n")
	}
	for _, row := range sh.Rows {
		parts := make([]string, 0, len(row))
		for _, c := range row {
			if c.IsNum {
				parts = append(parts, strconv.FormatFloat(c.Num, 'f', -1, 64))
			} else {
				s := c.Text
				if strings.ContainsAny(s, ",\"\r\n") {
					s = `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
				}
				parts = append(parts, s)
			}
		}
		b.WriteString(strings.Join(parts, ","))
		b.WriteString("\r\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0644)
}
