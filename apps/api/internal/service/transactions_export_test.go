package service

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

func TestSanitizeSpreadsheetText(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"Kopi susu", "Kopi susu"},
		{"=SUM(A1:A2)", "'=SUM(A1:A2)"},
		{"+628123456", "'+628123456"},
		{"-15000", "'-15000"},
		{"@cmd", "'@cmd"},
		{"\tcmd", "'\tcmd"},
		{"\rcmd", "'\rcmd"},
		{"  =1+1", "'  =1+1"},
		{"\t +cmd", "'\t +cmd"},
	}
	for _, tc := range cases {
		if got := sanitizeSpreadsheetText(tc.in); got != tc.want {
			t.Errorf("sanitizeSpreadsheetText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestExportPeriodSlugAndFilename(t *testing.T) {
	loc := period.Location("Asia/Jakarta")
	now := time.Date(2026, time.December, 11, 14, 0, 0, 0, loc)

	t.Run("calendar month filename", func(t *testing.T) {
		win, err := resolveExportWindow(ExportTransactionsInput{Period: "this_month"}, loc, now, 1)
		if err != nil {
			t.Fatalf("resolveExportWindow error = %v", err)
		}
		if win.Slug != "2026-12" {
			t.Fatalf("slug = %q, want 2026-12", win.Slug)
		}
		if got := exportFilename("expense", win.Slug, "xlsx"); got != "fisca-pengeluaran-2026-12.xlsx" {
			t.Errorf("filename = %q, want fisca-pengeluaran-2026-12.xlsx", got)
		}
	})

	t.Run("payday 16 cycle filename", func(t *testing.T) {
		win, err := resolveExportWindow(ExportTransactionsInput{Period: "this_month"}, loc, now, 16)
		if err != nil {
			t.Fatalf("resolveExportWindow error = %v", err)
		}
		if win.Slug != "2026-11-16_2026-12-15" {
			t.Fatalf("slug = %q, want 2026-11-16_2026-12-15", win.Slug)
		}
		if got := exportFilename("expense", win.Slug, "csv"); got != "fisca-pengeluaran-2026-11-16_2026-12-15.csv" {
			t.Errorf("filename = %q, want fisca-pengeluaran-2026-11-16_2026-12-15.csv", got)
		}
	})

	t.Run("single day and scopes", func(t *testing.T) {
		win, err := resolveExportWindow(ExportTransactionsInput{From: "2026-12-11", To: "2026-12-11"}, loc, now, 16)
		if err != nil {
			t.Fatalf("resolveExportWindow single day error = %v", err)
		}
		if win.Slug != "2026-12-11" {
			t.Fatalf("slug = %q, want 2026-12-11", win.Slug)
		}
		if got := exportFilename("income", win.Slug, "csv"); got != "fisca-pemasukan-2026-12-11.csv" {
			t.Errorf("income filename = %q", got)
		}
		if got := exportFilename("transfer", win.Slug, "xlsx"); got != "fisca-transfer-2026-12-11.xlsx" {
			t.Errorf("transfer filename = %q", got)
		}
		if got := exportFilename("", win.Slug, "csv"); got != "fisca-transaksi-2026-12-11.csv" {
			t.Errorf("all filename = %q", got)
		}
	})

	t.Run("rejects inverted date range", func(t *testing.T) {
		_, err := resolveExportWindow(ExportTransactionsInput{From: "2026-12-12", To: "2026-12-10"}, loc, now, 1)
		if err == nil {
			t.Fatal("expected inverted range to fail")
		}
	})
}

func TestRenderTransactionsCSV(t *testing.T) {
	loc := period.Location("Asia/Jakarta")
	now := time.Date(2026, time.December, 11, 14, 0, 0, 0, loc)
	cashID := uuid.New()
	bankID := uuid.New()
	ewalletID := uuid.New()
	foodCatID := uuid.New()

	cache := &txNameCache{
		accounts: map[string]generated.Account{
			cashID.String():    {Name: "Dompet Tunai"},
			bankID.String():    {Name: "BCA"},
			ewalletID.String(): {Name: "GoPay"},
		},
		categories: map[string]generated.Category{
			foodCatID.String(): {Name: "Makanan & Minuman"},
		},
		accountsLoaded:   true,
		categoriesLoaded: true,
	}

	notes := "catatan"
	rows := []generated.Transaction{
		{
			ID:          pgUUIDValue(uuid.New()),
			Type:        "expense",
			Amount:      45000,
			Currency:    "IDR",
			Description: "=SUM(A1)",
			CategoryID:  pgUUIDValue(foodCatID),
			AccountID:   pgUUIDValue(cashID),
			OccurredAt:  timeStampValue(time.Date(2026, time.December, 10, 2, 15, 0, 0, time.UTC)), // 09:15 WIB
			Notes:       &notes,
			Source:      "chat",
		},
		{
			ID:            pgUUIDValue(uuid.New()),
			Type:          "transfer",
			Amount:        250000,
			Currency:      "IDR",
			Description:   "Top up e-wallet",
			FromAccountID: pgUUIDValue(bankID),
			ToAccountID:   pgUUIDValue(ewalletID),
			OccurredAt:    timeStampValue(time.Date(2026, time.December, 9, 10, 30, 0, 0, time.UTC)), // 17:30 WIB
			Source:        "manual",
		},
	}

	win, err := resolveExportWindow(ExportTransactionsInput{Period: "this_month"}, loc, now, 16)
	if err != nil {
		t.Fatalf("resolveExportWindow: %v", err)
	}
	report := buildExportReport(rows, cache, win, "", 16, loc, now)
	if report.TotalExpense != 45000 || report.TotalIncome != 0 || report.TotalTransfer != 250000 || report.NetCashflow != -45000 {
		t.Fatalf("unexpected report totals: %+v", report)
	}

	raw, err := renderTransactionsCSV(report)
	if err != nil {
		t.Fatalf("renderTransactionsCSV error = %v", err)
	}
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("CSV output must start with UTF-8 BOM")
	}

	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})))
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("CSV rows = %d, want 3 (header + 2 rows)", len(records))
	}
	if records[0][6] != "Nominal (IDR)" {
		t.Errorf("header[6] = %q, want Nominal (IDR)", records[0][6])
	}
	if records[1][0] != "2026-12-10" || records[1][1] != "09:15" {
		t.Errorf("row 1 local datetime = %s %s, want 2026-12-10 09:15", records[1][0], records[1][1])
	}
	if records[1][3] != "'=SUM(A1)" {
		t.Errorf("row 1 description = %q, want neutralized '=SUM(A1)", records[1][3])
	}
	if records[1][6] != "45000" {
		t.Errorf("row 1 amount = %q, want exact integer 45000", records[1][6])
	}
	if records[2][4] != "Transfer" || records[2][5] != "BCA -> GoPay" || records[2][6] != "250000" {
		t.Errorf("row 2 transfer = %v", records[2])
	}
}

func TestRenderTransactionsXLSX(t *testing.T) {
	loc := period.Location("Asia/Jakarta")
	now := time.Date(2026, time.December, 11, 14, 0, 0, 0, loc)
	cashID := uuid.New()
	catFood := uuid.New()

	cache := &txNameCache{
		accounts: map[string]generated.Account{
			cashID.String(): {Name: "Cash"},
		},
		categories: map[string]generated.Category{
			catFood.String(): {Name: "Makan & Minum"},
		},
		accountsLoaded:   true,
		categoriesLoaded: true,
	}

	rows := []generated.Transaction{
		{
			ID:          pgUUIDValue(uuid.New()),
			Type:        "expense",
			Amount:      120000,
			Currency:    "IDR",
			Description: "=1+1 & Kopi\x00",
			CategoryID:  pgUUIDValue(catFood),
			AccountID:   pgUUIDValue(cashID),
			OccurredAt:  timeStampValue(time.Date(2026, time.December, 11, 5, 0, 0, 0, time.UTC)),
			Source:      "manual",
		},
		{
			ID:          pgUUIDValue(uuid.New()),
			Type:        "income",
			Amount:      500000,
			Currency:    "IDR",
			Description: "Bonus",
			AccountID:   pgUUIDValue(cashID),
			OccurredAt:  timeStampValue(time.Date(2026, time.December, 10, 5, 0, 0, 0, time.UTC)),
			Source:      "manual",
		},
	}

	t.Run("workbook with summary and transactions", func(t *testing.T) {
		win, _ := resolveExportWindow(ExportTransactionsInput{Period: "this_month"}, loc, now, 16)
		report := buildExportReport(rows, cache, win, "", 16, loc, now)

		raw, err := renderTransactionsXLSX(report)
		if err != nil {
			t.Fatalf("renderTransactionsXLSX error = %v", err)
		}
		if !bytes.HasPrefix(raw, []byte{'P', 'K', 0x03, 0x04}) {
			t.Fatal("XLSX must start with ZIP magic bytes")
		}

		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			t.Fatalf("open xlsx zip: %v", err)
		}
		entries := map[string]string{}
		for _, f := range zr.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatalf("open %s: %v", f.Name, err)
			}
			body, err := io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				t.Fatalf("read %s: %v", f.Name, err)
			}
			dec := xml.NewDecoder(bytes.NewReader(body))
			for {
				_, err := dec.Token()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("invalid XML in %s: %v\n%s", f.Name, err, string(body))
				}
			}
			entries[f.Name] = string(body)
		}

		for _, required := range []string{
			"[Content_Types].xml",
			"_rels/.rels",
			"xl/workbook.xml",
			"xl/_rels/workbook.xml.rels",
			"xl/styles.xml",
			"xl/worksheets/sheet1.xml",
			"xl/worksheets/sheet2.xml",
		} {
			if _, ok := entries[required]; !ok {
				t.Errorf("missing xlsx entry %s", required)
			}
		}

		sheet1 := entries["xl/worksheets/sheet1.xml"]
		for _, want := range []string{"16 November - 15 Desember 2026", "Tanggal 16", "<v>120000</v>", "<v>500000</v>", "<v>380000</v>", "Makan &amp; Minum"} {
			if !strings.Contains(sheet1, want) {
				t.Errorf("sheet1 missing %q", want)
			}
		}

		sheet2 := entries["xl/worksheets/sheet2.xml"]
		for _, want := range []string{"&#39;=1+1 &amp; Kopi", "<v>120000</v>", `autoFilter ref="A1:M3"`} {
			if !strings.Contains(sheet2, want) {
				t.Errorf("sheet2 missing %q", want)
			}
		}
		var parsedSheet struct {
			Rows []struct {
				Cells []struct {
					Ref   string `xml:"r,attr"`
					Value string `xml:"v"`
					Text  string `xml:"is>t"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := xml.Unmarshal([]byte(sheet2), &parsedSheet); err != nil {
			t.Fatalf("unmarshal sheet2: %v", err)
		}
		if got := parsedSheet.Rows[1].Cells[3].Text; got != "'=1+1 & Kopi" {
			t.Errorf("decoded D2 text = %q, want %q", got, "'=1+1 & Kopi")
		}
	})

	t.Run("empty dataset produces valid workbook", func(t *testing.T) {
		win, _ := resolveExportWindow(ExportTransactionsInput{Period: "this_month"}, loc, now, 16)
		report := buildExportReport(nil, cache, win, "expense", 16, loc, now)

		raw, err := renderTransactionsXLSX(report)
		if err != nil {
			t.Fatalf("renderTransactionsXLSX empty error = %v", err)
		}
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			t.Fatalf("open empty xlsx zip: %v", err)
		}
		for _, f := range zr.File {
			rc, _ := f.Open()
			body, _ := io.ReadAll(rc)
			_ = rc.Close()
			if f.Name == "xl/worksheets/sheet1.xml" && !strings.Contains(string(body), "Belum ada pengeluaran pada periode ini.") {
				t.Errorf("expected empty breakdown message in sheet1")
			}
			if f.Name == "xl/worksheets/sheet2.xml" && !strings.Contains(string(body), `autoFilter ref="A1:M1"`) {
				t.Errorf("expected header-only autoFilter ref A1:M1 in sheet2")
			}
		}
	})
}
