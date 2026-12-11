package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

const (
	maxExportRows         = 10000
	exportContentTypeCSV  = "text/csv; charset=utf-8"
	exportContentTypeXLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

// ExportTransactionsInput configures the GET /transactions/export query.
type ExportTransactionsInput struct {
	Format     string
	Type       string
	CategoryID string
	AccountID  string
	Q          string
	Period     string
	From       string
	To         string
}

// TransactionExport holds a generated CSV or Excel workbook ready to stream.
type TransactionExport struct {
	Filename    string
	ContentType string
	RowCount    int
	Data        []byte
}

type exportWindow struct {
	HasFrom bool
	FromTs  time.Time
	HasTo   bool
	ToTs    time.Time
	Label   string
	Slug    string
}

type exportRow struct {
	Date          string
	Time          string
	TypeLabel     string
	RawType       string
	Description   string
	Category      string
	Account       string
	Amount        int64
	Currency      string
	PaymentMethod string
	Merchant      string
	Notes         string
	Source        string
	ID            string
}

type exportCategoryTotal struct {
	Name    string
	Count   int
	Total   int64
	Percent float64
}

type exportReport struct {
	Title             string
	PeriodLabel       string
	PeriodSlug        string
	ScopeLabel        string
	PaydayLabel       string
	Timezone          string
	GeneratedAt       string
	RowCount          int
	TotalExpense      int64
	TotalIncome       int64
	TotalTransfer     int64
	NetCashflow       int64
	CategoryBreakdown []exportCategoryTotal
	Rows              []exportRow
}

var exportHeaders = []string{
	"Tanggal",
	"Waktu",
	"Tipe",
	"Deskripsi",
	"Kategori",
	"Akun",
	"Nominal (IDR)",
	"Mata Uang",
	"Metode Bayar",
	"Merchant",
	"Catatan",
	"Sumber",
	"ID Transaksi",
}

// ExportTransactions queries active transactions in the resolved reporting window
// (calendar month, custom payday cycle, or explicit dates) and renders CSV or XLSX.
func (s *Service) ExportTransactions(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	in ExportTransactionsInput,
) (TransactionExport, error) {
	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "xlsx" {
		return TransactionExport{}, Invalid("format", "Format ekspor harus csv atau xlsx")
	}

	params := generated.ListTransactionsForExportParams{
		UserID:  pgUUIDValue(userID),
		MaxRows: maxExportRows,
	}

	txType := strings.TrimSpace(in.Type)
	if txType != "" {
		if txType != "income" && txType != "expense" && txType != "transfer" {
			return TransactionExport{}, Invalid("type", "Tipe transaksi harus income, expense, atau transfer")
		}
		params.Type = &txType
	}
	if catRaw := strings.TrimSpace(in.CategoryID); catRaw != "" {
		id, err := parseUUID(catRaw)
		if err != nil {
			return TransactionExport{}, err
		}
		params.CategoryID = pgUUIDValue(id)
	}
	if accRaw := strings.TrimSpace(in.AccountID); accRaw != "" {
		id, err := parseUUID(accRaw)
		if err != nil {
			return TransactionExport{}, err
		}
		params.AccountID = pgUUIDValue(id)
	}
	if qstr := strings.TrimSpace(in.Q); qstr != "" {
		if len([]rune(qstr)) > 100 {
			return TransactionExport{}, Invalid("q", "Pencarian maksimal 100 karakter")
		}
		params.Q = &qstr
	}

	loc, paydayDay, err := s.UserPeriodPrefs(ctx, q, userID)
	if err != nil {
		return TransactionExport{}, err
	}
	now := s.Now()

	win, err := resolveExportWindow(in, loc, now, paydayDay)
	if err != nil {
		return TransactionExport{}, err
	}
	if win.HasFrom {
		params.FromTs = timeStampValue(win.FromTs)
	}
	if win.HasTo {
		params.ToTs = timeStampValue(win.ToTs)
	}

	rows, err := q.ListTransactionsForExport(ctx, params)
	if err != nil {
		return TransactionExport{}, mapDBError(err)
	}

	cache := newTxNameCache(ctx, q, pgUUIDValue(userID))
	report := buildExportReport(rows, cache, win, txType, paydayDay, loc, now)

	var data []byte
	var contentType string
	switch format {
	case "csv":
		data, err = renderTransactionsCSV(report)
		contentType = exportContentTypeCSV
	case "xlsx":
		data, err = renderTransactionsXLSX(report)
		contentType = exportContentTypeXLSX
	}
	if err != nil {
		return TransactionExport{}, err
	}

	return TransactionExport{
		Filename:    exportFilename(txType, report.PeriodSlug, format),
		ContentType: contentType,
		RowCount:    len(report.Rows),
		Data:        data,
	}, nil
}

func resolveExportWindow(in ExportTransactionsInput, loc *time.Location, now time.Time, paydayDay int) (exportWindow, error) {
	if loc == nil {
		loc = period.Location("")
	}
	fromRaw := strings.TrimSpace(in.From)
	toRaw := strings.TrimSpace(in.To)
	periodRaw := strings.TrimSpace(in.Period)

	if fromRaw == "" && toRaw == "" {
		if periodRaw == "" {
			periodRaw = "this_month"
		}
		r, err := period.ParseWithPayday(periodRaw, loc, now, paydayDay)
		if err != nil {
			return exportWindow{}, Invalid("period", err.Error())
		}
		return exportWindow{
			HasFrom: true,
			FromTs:  r.Start,
			HasTo:   true,
			ToTs:    r.End,
			Label:   r.Label,
			Slug:    periodRangeSlug(r.StartDate, r.EndDate, loc),
		}, nil
	}

	var win exportWindow
	if periodRaw != "" {
		r, err := period.ParseWithPayday(periodRaw, loc, now, paydayDay)
		if err != nil {
			return exportWindow{}, Invalid("period", err.Error())
		}
		win.HasFrom = true
		win.FromTs = r.Start
		win.HasTo = true
		win.ToTs = r.End
	}
	if fromRaw != "" {
		fromTs, err := parseBoundary(fromRaw, loc)
		if err != nil {
			return exportWindow{}, Invalid("from", "Format tanggal tidak valid")
		}
		win.HasFrom = true
		win.FromTs = fromTs
	}
	if toRaw != "" {
		toTs, err := parseInclusiveEndBoundary(toRaw, loc)
		if err != nil {
			return exportWindow{}, Invalid("to", "Format tanggal tidak valid")
		}
		win.HasTo = true
		win.ToTs = toTs
	}
	if win.HasFrom && win.HasTo && !win.FromTs.Before(win.ToTs) {
		return exportWindow{}, Invalid("to", "Tanggal akhir harus setelah atau sama dengan tanggal mulai")
	}

	win.Label, win.Slug = customWindowLabelAndSlug(win, loc)
	return win, nil
}

func parseInclusiveEndBoundary(raw string, loc *time.Location) (time.Time, error) {
	if len(raw) == 10 {
		t, err := time.ParseInLocation("2006-01-02", raw, loc)
		if err != nil {
			return time.Time{}, err
		}
		return t.AddDate(0, 0, 1).UTC(), nil
	}
	return parseBoundary(raw, loc)
}

func periodRangeSlug(startDate, endDate time.Time, loc *time.Location) string {
	start := startDate.In(loc)
	end := endDate.In(loc)
	if start.Day() == 1 && start.AddDate(0, 1, 0).Equal(end) {
		return start.Format("2006-01")
	}
	lastDay := end.AddDate(0, 0, -1)
	if start.Format("2006-01-02") == lastDay.Format("2006-01-02") {
		return start.Format("2006-01-02")
	}
	return start.Format("2006-01-02") + "_" + lastDay.Format("2006-01-02")
}

func customWindowLabelAndSlug(win exportWindow, loc *time.Location) (string, string) {
	switch {
	case win.HasFrom && win.HasTo:
		startLocal := win.FromTs.In(loc)
		endLocal := win.ToTs.In(loc)
		if startLocal.Day() == 1 && startLocal.Hour() == 0 && startLocal.Minute() == 0 &&
			startLocal.AddDate(0, 1, 0).Equal(endLocal) {
			return fmt.Sprintf("%s %d", indonesianMonth(startLocal.Month()), startLocal.Year()), startLocal.Format("2006-01")
		}
		endInclusive := endLocal.Add(-time.Nanosecond)
		startStr := startLocal.Format("2006-01-02")
		endStr := endInclusive.Format("2006-01-02")
		if startStr == endStr {
			return formatShortIndoDate(startLocal), startStr
		}
		return formatShortIndoDate(startLocal) + " - " + formatShortIndoDate(endInclusive), startStr + "_" + endStr
	case win.HasFrom:
		startLocal := win.FromTs.In(loc)
		return "Mulai " + formatShortIndoDate(startLocal), "dari-" + startLocal.Format("2006-01-02")
	case win.HasTo:
		endInclusive := win.ToTs.In(loc).Add(-time.Nanosecond)
		return "Sampai " + formatShortIndoDate(endInclusive), "sampai-" + endInclusive.Format("2006-01-02")
	default:
		return "Semua tanggal", "semua"
	}
}

func formatShortIndoDate(t time.Time) string {
	return fmt.Sprintf("%d %s %d", t.Day(), indonesianMonth(t.Month()), t.Year())
}

func indonesianMonth(m time.Month) string {
	names := [...]string{
		"Januari", "Februari", "Maret", "April", "Mei", "Juni",
		"Juli", "Agustus", "September", "Oktober", "November", "Desember",
	}
	if m < time.January || m > time.December {
		return ""
	}
	return names[m-1]
}

func exportFilename(txType, slug, format string) string {
	prefix := "fisca-transaksi"
	switch txType {
	case "expense":
		prefix = "fisca-pengeluaran"
	case "income":
		prefix = "fisca-pemasukan"
	case "transfer":
		prefix = "fisca-transfer"
	}
	safeSlug := sanitizeFilenameSlug(slug)
	if safeSlug == "" {
		safeSlug = "laporan"
	}
	return fmt.Sprintf("%s-%s.%s", prefix, safeSlug, format)
}

func sanitizeFilenameSlug(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		case r == '.':
			// Collapse ranges such as 2026-11-16..2026-12-15 safely if passed directly.
			if b.Len() > 0 && b.String()[b.Len()-1] != '_' {
				b.WriteByte('_')
			}
		}
	}
	return strings.Trim(b.String(), "_-")
}

func buildExportReport(
	rows []generated.Transaction,
	cache *txNameCache,
	win exportWindow,
	txType string,
	paydayDay int,
	loc *time.Location,
	now time.Time,
) exportReport {
	if loc == nil {
		loc = period.Location("")
	}
	paydayDay = period.NormalizePayday(paydayDay)
	paydayLabel := "Tanggal 1 (Kalender)"
	if paydayDay > 1 {
		paydayLabel = fmt.Sprintf("Tanggal %d", paydayDay)
	}

	title := "Laporan Transaksi"
	scopeLabel := "Semua transaksi"
	switch txType {
	case "expense":
		title = "Laporan Pengeluaran"
		scopeLabel = "Pengeluaran"
	case "income":
		title = "Laporan Pemasukan"
		scopeLabel = "Pemasukan"
	case "transfer":
		title = "Laporan Transfer"
		scopeLabel = "Transfer"
	}

	type catAgg struct {
		count int
		total int64
	}
	catTotals := map[string]*catAgg{}

	report := exportReport{
		Title:       title,
		PeriodLabel: win.Label,
		PeriodSlug:  win.Slug,
		ScopeLabel:  scopeLabel,
		PaydayLabel: paydayLabel,
		Timezone:    loc.String(),
		GeneratedAt: now.In(loc).Format("2006-01-02 15:04"),
		RowCount:    len(rows),
		Rows:        make([]exportRow, 0, len(rows)),
	}

	for _, row := range rows {
		dto := transactionDTO(row, cache)
		occurredLocal := timestamp(row.OccurredAt).In(loc)

		catName := "Tanpa kategori"
		if dto.Type == "transfer" {
			catName = "Transfer"
		} else if dto.CategoryName != nil && strings.TrimSpace(*dto.CategoryName) != "" {
			catName = strings.TrimSpace(*dto.CategoryName)
		}

		accountName := formatExportAccount(dto)
		currency := strings.TrimSpace(dto.Currency)
		if currency == "" {
			currency = "IDR"
		}

		report.Rows = append(report.Rows, exportRow{
			Date:          occurredLocal.Format("2006-01-02"),
			Time:          occurredLocal.Format("15:04"),
			TypeLabel:     exportTypeLabel(dto.Type),
			RawType:       dto.Type,
			Description:   dto.Description,
			Category:      catName,
			Account:       accountName,
			Amount:        dto.Amount,
			Currency:      currency,
			PaymentMethod: derefExportString(dto.PaymentMethod),
			Merchant:      derefExportString(dto.MerchantName),
			Notes:         derefExportString(dto.Notes),
			Source:        exportSourceLabel(dto.Source),
			ID:            dto.ID,
		})

		switch dto.Type {
		case "expense":
			report.TotalExpense += dto.Amount
			agg, ok := catTotals[catName]
			if !ok {
				agg = &catAgg{}
				catTotals[catName] = agg
			}
			agg.count++
			agg.total += dto.Amount
		case "income":
			report.TotalIncome += dto.Amount
		case "transfer":
			report.TotalTransfer += dto.Amount
		}
	}

	// Transfers move money between own accounts and never change net cashflow.
	report.NetCashflow = report.TotalIncome - report.TotalExpense

	breakdown := make([]exportCategoryTotal, 0, len(catTotals))
	for name, agg := range catTotals {
		pct := 0.0
		if report.TotalExpense > 0 {
			pct = float64(agg.total) / float64(report.TotalExpense)
		}
		breakdown = append(breakdown, exportCategoryTotal{
			Name:    name,
			Count:   agg.count,
			Total:   agg.total,
			Percent: pct,
		})
	}
	sort.Slice(breakdown, func(i, j int) bool {
		if breakdown[i].Total != breakdown[j].Total {
			return breakdown[i].Total > breakdown[j].Total
		}
		return breakdown[i].Name < breakdown[j].Name
	})
	report.CategoryBreakdown = breakdown
	return report
}

func formatExportAccount(dto TransactionDTO) string {
	if dto.Type == "transfer" {
		from := strings.TrimSpace(derefExportString(dto.FromAccountName))
		to := strings.TrimSpace(derefExportString(dto.ToAccountName))
		switch {
		case from != "" && to != "":
			return from + " -> " + to
		case from != "":
			return from
		case to != "":
			return to
		default:
			return "-"
		}
	}
	if name := strings.TrimSpace(derefExportString(dto.AccountName)); name != "" {
		return name
	}
	return "-"
}

func derefExportString(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

func exportTypeLabel(t string) string {
	switch t {
	case "expense":
		return "Pengeluaran"
	case "income":
		return "Pemasukan"
	case "transfer":
		return "Transfer"
	default:
		return t
	}
}

func exportSourceLabel(s string) string {
	switch s {
	case "chat":
		return "Chat"
	case "voice":
		return "Suara"
	case "manual":
		return "Manual"
	default:
		return s
	}
}

// sanitizeSpreadsheetText neutralizes formula injection in CSV/Excel cells by
// prefixing an apostrophe when a string begins with =, +, -, @, tab, or CR
// (directly or after leading spaces/tabs).
func sanitizeSpreadsheetText(raw string) string {
	if raw == "" {
		return ""
	}
	if isFormulaPrefix(raw[0]) {
		return "'" + raw
	}
	trimmed := strings.TrimLeft(raw, " \t")
	if trimmed != "" && isFormulaPrefix(trimmed[0]) {
		return "'" + raw
	}
	return raw
}

func isFormulaPrefix(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r':
		return true
	default:
		return false
	}
}

func renderTransactionsCSV(report exportReport) ([]byte, error) {
	var buf bytes.Buffer
	// Write UTF-8 BOM so Microsoft Excel auto-detects UTF-8 characters cleanly.
	buf.Write([]byte{0xEF, 0xBB, 0xBF})

	w := csv.NewWriter(&buf)
	w.UseCRLF = true

	if err := w.Write(exportHeaders); err != nil {
		return nil, fmt.Errorf("write csv header: %w", err)
	}
	for _, row := range report.Rows {
		record := []string{
			sanitizeSpreadsheetText(row.Date),
			sanitizeSpreadsheetText(row.Time),
			sanitizeSpreadsheetText(row.TypeLabel),
			sanitizeSpreadsheetText(row.Description),
			sanitizeSpreadsheetText(row.Category),
			sanitizeSpreadsheetText(row.Account),
			strconv.FormatInt(row.Amount, 10),
			sanitizeSpreadsheetText(row.Currency),
			sanitizeSpreadsheetText(row.PaymentMethod),
			sanitizeSpreadsheetText(row.Merchant),
			sanitizeSpreadsheetText(row.Notes),
			sanitizeSpreadsheetText(row.Source),
			sanitizeSpreadsheetText(row.ID),
		}
		if err := w.Write(record); err != nil {
			return nil, fmt.Errorf("write csv row: %w", err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, fmt.Errorf("flush csv: %w", err)
	}
	return buf.Bytes(), nil
}

// ---------------------------------------------------------------------------
// Minimal pure-stdlib OOXML (.xlsx) writer (two sheets: Ringkasan, Transaksi)
// ---------------------------------------------------------------------------

type xlsxCellKind int

const (
	xlsxText xlsxCellKind = iota
	xlsxNumber
)

type xlsxCell struct {
	Kind   xlsxCellKind
	Text   string
	Number string
	Style  int
}

func xlsxTextCell(text string, style int) xlsxCell {
	return xlsxCell{Kind: xlsxText, Text: sanitizeSpreadsheetText(text), Style: style}
}

func xlsxRawLabelCell(text string, style int) xlsxCell {
	return xlsxCell{Kind: xlsxText, Text: text, Style: style}
}

func xlsxIntCell(v int64, style int) xlsxCell {
	return xlsxCell{Kind: xlsxNumber, Number: strconv.FormatInt(v, 10), Style: style}
}

func xlsxFloatCell(v float64, style int) xlsxCell {
	return xlsxCell{Kind: xlsxNumber, Number: strconv.FormatFloat(v, 'f', 6, 64), Style: style}
}

func renderTransactionsXLSX(report exportReport) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	files := []struct {
		name    string
		content string
	}{
		{"[Content_Types].xml", xlsxContentTypesXML()},
		{"_rels/.rels", xlsxRootRelsXML()},
		{"xl/workbook.xml", xlsxWorkbookXML()},
		{"xl/_rels/workbook.xml.rels", xlsxWorkbookRelsXML()},
		{"xl/styles.xml", xlsxStylesXML()},
		{"xl/worksheets/sheet1.xml", buildSummarySheetXML(report)},
		{"xl/worksheets/sheet2.xml", buildTransactionsSheetXML(report.Rows)},
	}

	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			return nil, fmt.Errorf("create zip entry %s: %w", f.name, err)
		}
		if _, err := w.Write([]byte(f.content)); err != nil {
			return nil, fmt.Errorf("write zip entry %s: %w", f.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("close xlsx zip: %w", err)
	}
	return buf.Bytes(), nil
}

func xlsxContentTypesXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
  <Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
  <Override PartName="/xl/worksheets/sheet2.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
  <Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>
</Types>`
}

func xlsxRootRelsXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>`
}

func xlsxWorkbookXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets>
    <sheet name="Ringkasan" sheetId="1" r:id="rId1"/>
    <sheet name="Transaksi" sheetId="2" r:id="rId2"/>
  </sheets>
</workbook>`
}

func xlsxWorkbookRelsXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/>
  <Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
</Relationships>`
}

func xlsxStylesXML() string {
	// Two default fills (none and gray125) are required by OOXML before custom fills.
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <numFmts count="1">
    <numFmt numFmtId="164" formatCode="0.0%"/>
  </numFmts>
  <fonts count="2">
    <font>
      <sz val="11"/>
      <name val="Calibri"/>
    </font>
    <font>
      <b/>
      <sz val="11"/>
      <name val="Calibri"/>
    </font>
  </fonts>
  <fills count="3">
    <fill><patternFill patternType="none"/></fill>
    <fill><patternFill patternType="gray125"/></fill>
    <fill>
      <patternFill patternType="solid">
        <fgColor rgb="FFE8F5EE"/>
        <bgColor indexed="64"/>
      </patternFill>
    </fill>
  </fills>
  <borders count="2">
    <border><left/><right/><top/><bottom/><diagonal/></border>
    <border>
      <left/>
      <right/>
      <top/>
      <bottom style="thin"><color rgb="FFD0D7DE"/></bottom>
      <diagonal/>
    </border>
  </borders>
  <cellStyleXfs count="1">
    <xf numFmtId="0" fontId="0" fillId="0" borderId="0"/>
  </cellStyleXfs>
  <cellXfs count="6">
    <xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>
    <xf numFmtId="0" fontId="1" fillId="2" borderId="1" xfId="0" applyFont="1" applyFill="1" applyBorder="1"/>
    <xf numFmtId="3" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>
    <xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>
    <xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>
    <xf numFmtId="3" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1" applyNumberFormat="1"/>
  </cellXfs>
  <cellStyles count="1">
    <cellStyle name="Normal" xfId="0" builtinId="0"/>
  </cellStyles>
</styleSheet>`
}

func buildSummarySheetXML(report exportReport) string {
	rows := [][]xlsxCell{
		{xlsxRawLabelCell("FISCA - "+report.Title, 3)},
		{xlsxRawLabelCell("Periode", 3), xlsxTextCell(report.PeriodLabel, 0)},
		{xlsxRawLabelCell("Siklus Bulanan", 3), xlsxTextCell(report.PaydayLabel, 0)},
		{xlsxRawLabelCell("Cakupan Data", 3), xlsxTextCell(report.ScopeLabel, 0)},
		{xlsxRawLabelCell("Zona Waktu", 3), xlsxTextCell(report.Timezone, 0)},
		{xlsxRawLabelCell("Diekspor Pada", 3), xlsxTextCell(report.GeneratedAt, 0)},
		{},
		{xlsxRawLabelCell("Ringkasan Keuangan", 1), xlsxRawLabelCell("Nilai (IDR / Jumlah)", 1)},
		{xlsxRawLabelCell("Total Pengeluaran", 0), xlsxIntCell(report.TotalExpense, 5)},
		{xlsxRawLabelCell("Total Pemasukan", 0), xlsxIntCell(report.TotalIncome, 2)},
		{xlsxRawLabelCell("Arus Kas Bersih", 0), xlsxIntCell(report.NetCashflow, 5)},
	}
	if report.TotalTransfer > 0 {
		rows = append(rows, []xlsxCell{xlsxRawLabelCell("Total Transfer (Antar Akun)", 0), xlsxIntCell(report.TotalTransfer, 2)})
	}
	rows = append(rows,
		[]xlsxCell{xlsxRawLabelCell("Jumlah Transaksi", 0), xlsxIntCell(int64(report.RowCount), 2)},
		nil,
		[]xlsxCell{
			xlsxRawLabelCell("Kategori Pengeluaran", 1),
			xlsxRawLabelCell("Jumlah Transaksi", 1),
			xlsxRawLabelCell("Total (IDR)", 1),
			xlsxRawLabelCell("Porsi", 1),
		},
	)

	if len(report.CategoryBreakdown) == 0 {
		rows = append(rows, []xlsxCell{xlsxRawLabelCell("Belum ada pengeluaran pada periode ini.", 0)})
	} else {
		for _, cat := range report.CategoryBreakdown {
			rows = append(rows, []xlsxCell{
				xlsxTextCell(cat.Name, 0),
				xlsxIntCell(int64(cat.Count), 2),
				xlsxIntCell(cat.Total, 2),
				xlsxFloatCell(cat.Percent, 4),
			})
		}
	}

	colWidths := []float64{34, 24, 20, 14}
	return renderWorksheetXML(rows, colWidths, false, "")
}

func buildTransactionsSheetXML(txRows []exportRow) string {
	rows := make([][]xlsxCell, 0, 1+len(txRows))
	header := make([]xlsxCell, 0, len(exportHeaders))
	for _, h := range exportHeaders {
		header = append(header, xlsxRawLabelCell(h, 1))
	}
	rows = append(rows, header)

	for _, row := range txRows {
		rows = append(rows, []xlsxCell{
			xlsxTextCell(row.Date, 0),
			xlsxTextCell(row.Time, 0),
			xlsxTextCell(row.TypeLabel, 0),
			xlsxTextCell(row.Description, 0),
			xlsxTextCell(row.Category, 0),
			xlsxTextCell(row.Account, 0),
			xlsxIntCell(row.Amount, 2),
			xlsxTextCell(row.Currency, 0),
			xlsxTextCell(row.PaymentMethod, 0),
			xlsxTextCell(row.Merchant, 0),
			xlsxTextCell(row.Notes, 0),
			xlsxTextCell(row.Source, 0),
			xlsxTextCell(row.ID, 0),
		})
	}

	colWidths := []float64{13, 8, 14, 34, 22, 24, 16, 11, 16, 20, 28, 10, 38}
	lastRow := max(1, 1+len(txRows))
	autoFilterRef := fmt.Sprintf("A1:%s%d", excelColName(len(exportHeaders)), lastRow)
	return renderWorksheetXML(rows, colWidths, true, autoFilterRef)
}

func renderWorksheetXML(rows [][]xlsxCell, colWidths []float64, freezeHeader bool, autoFilterRef string) string {
	var b strings.Builder
	b.Grow(4096)
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteByte('\n')
	b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)

	if freezeHeader {
		b.WriteString(`<sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`)
	}

	if len(colWidths) > 0 {
		b.WriteString(`<cols>`)
		for i, w := range colWidths {
			idx := i + 1
			fmt.Fprintf(&b, `<col min="%d" max="%d" width="%.1f" customWidth="1"/>`, idx, idx, w)
		}
		b.WriteString(`</cols>`)
	}

	b.WriteString(`<sheetData>`)
	for rowIdx, cells := range rows {
		if len(cells) == 0 {
			continue
		}
		rowNum := rowIdx + 1
		fmt.Fprintf(&b, `<row r="%d">`, rowNum)
		for colIdx, cell := range cells {
			ref := fmt.Sprintf("%s%d", excelColName(colIdx+1), rowNum)
			switch cell.Kind {
			case xlsxNumber:
				if cell.Style > 0 {
					fmt.Fprintf(&b, `<c r="%s" s="%d"><v>%s</v></c>`, ref, cell.Style, cell.Number)
				} else {
					fmt.Fprintf(&b, `<c r="%s"><v>%s</v></c>`, ref, cell.Number)
				}
			default:
				if cell.Style > 0 {
					fmt.Fprintf(&b, `<c r="%s" t="inlineStr" s="%d"><is><t xml:space="preserve">`, ref, cell.Style)
				} else {
					fmt.Fprintf(&b, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">`, ref)
				}
				writeXMLText(&b, cell.Text)
				b.WriteString(`</t></is></c>`)
			}
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData>`)

	if autoFilterRef != "" {
		fmt.Fprintf(&b, `<autoFilter ref="%s"/>`, autoFilterRef)
	}
	b.WriteString(`</worksheet>`)
	return b.String()
}

func writeXMLText(b *strings.Builder, raw string) {
	if raw == "" {
		return
	}
	var clean strings.Builder
	clean.Grow(len(raw))
	for _, r := range raw {
		if r == utf8.RuneError {
			continue
		}
		// XML 1.0 forbids control characters below 0x20 except \t, \n, \r.
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0xFFFE || r == 0xFFFF {
			continue
		}
		clean.WriteRune(r)
	}
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(clean.String()))
	b.Write(escaped.Bytes())
}

func excelColName(col int) string {
	var out [8]byte
	pos := len(out)
	for col > 0 {
		col--
		pos--
		out[pos] = byte('A' + col%26)
		col /= 26
	}
	return string(out[pos:])
}
