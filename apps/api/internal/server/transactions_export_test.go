package server_test

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/period"
)

func TestTransactionsExportLifecycle(t *testing.T) {
	env := newEnv(t)
	token := env.newUser()
	loc := period.Location("Asia/Jakarta")
	now := time.Now().In(loc)

	// Set user payday to the 16th of each month.
	patchMe := env.call(token, http.MethodPatch, "/api/v1/me", map[string]any{
		"paydayDay": 16,
	}, "")
	if patchMe.Status != http.StatusOK {
		t.Fatalf("patch paydayDay = %d: %s", patchMe.Status, patchMe.Raw)
	}

	bcaResp := env.call(token, http.MethodPost, "/api/v1/accounts", map[string]any{
		"name": "BCA", "type": "bank", "openingBalance": 2000000, "isDefault": true,
	}, "")
	if bcaResp.Status != http.StatusCreated {
		t.Fatalf("create BCA = %d: %s", bcaResp.Status, bcaResp.Raw)
	}
	bcaID := dataOf(bcaResp)["id"].(string)

	gopayResp := env.call(token, http.MethodPost, "/api/v1/accounts", map[string]any{
		"name": "GoPay", "type": "ewallet", "openingBalance": 100000,
	}, "")
	if gopayResp.Status != http.StatusCreated {
		t.Fatalf("create GoPay = %d: %s", gopayResp.Status, gopayResp.Raw)
	}
	gopayID := dataOf(gopayResp)["id"].(string)

	cats := env.call(token, http.MethodGet, "/api/v1/categories?kind=expense", nil, "")
	if cats.Status != http.StatusOK {
		t.Fatalf("list categories = %d: %s", cats.Status, cats.Raw)
	}
	catList := listOf(cats)
	if len(catList) < 2 {
		t.Fatalf("expected >=2 default expense categories, got %d", len(catList))
	}
	cat1ID := catList[0].(map[string]any)["id"].(string)
	cat2ID := catList[1].(map[string]any)["id"].(string)

	currCycle := period.CurrentCycle(loc, now, 16)
	prevCycle := period.ShiftCycle(currCycle, -1, loc, 16)
	inCurrCycle := currCycle.StartDate.Add(12 * time.Hour).Format(time.RFC3339)
	inPrevCycle := prevCycle.StartDate.Add(12 * time.Hour).Format(time.RFC3339)

	// Current cycle active expense with formula-like description (must be neutralized).
	expCurr := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type":        "expense",
		"amount":      45000,
		"description": "=SUM(A1)",
		"categoryId":  cat1ID,
		"accountId":   bcaID,
		"occurredAt":  inCurrCycle,
		"source":      "manual",
	}, uuid.NewString())
	if expCurr.Status != http.StatusCreated {
		t.Fatalf("create current expense = %d: %s", expCurr.Status, expCurr.Raw)
	}

	// Second current cycle expense on GoPay + second category (for filter checks).
	expCat2 := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type":        "expense",
		"amount":      30000,
		"description": "Ojek pagi",
		"categoryId":  cat2ID,
		"accountId":   gopayID,
		"occurredAt":  inCurrCycle,
		"source":      "manual",
	}, uuid.NewString())
	if expCat2.Status != http.StatusCreated {
		t.Fatalf("create second category expense = %d: %s", expCat2.Status, expCat2.Raw)
	}

	// Voided current cycle expense (must be excluded from exports).
	expVoid := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type":        "expense",
		"amount":      99000,
		"description": "Salah input batal",
		"categoryId":  cat1ID,
		"accountId":   bcaID,
		"occurredAt":  inCurrCycle,
		"source":      "manual",
	}, uuid.NewString())
	if expVoid.Status != http.StatusCreated {
		t.Fatalf("create void target = %d: %s", expVoid.Status, expVoid.Raw)
	}
	voidID := dataOf(expVoid)["transaction"].(map[string]any)["id"].(string)
	voidRes := env.call(token, http.MethodPost, "/api/v1/transactions/"+voidID+"/void", map[string]any{
		"reason": "Salah input",
	}, uuid.NewString())
	if voidRes.Status != http.StatusOK {
		t.Fatalf("void expense = %d: %s", voidRes.Status, voidRes.Raw)
	}

	// Previous payday cycle expense (appears in last_month, excluded from this_month).
	expPrev := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type":        "expense",
		"amount":      120000,
		"description": "Belanja siklus lalu",
		"categoryId":  cat1ID,
		"accountId":   bcaID,
		"occurredAt":  inPrevCycle,
		"source":      "manual",
	}, uuid.NewString())
	if expPrev.Status != http.StatusCreated {
		t.Fatalf("create prev cycle expense = %d: %s", expPrev.Status, expPrev.Raw)
	}

	// Current cycle income & transfer (transfer must stay out of expense/income totals).
	incCurr := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type":        "income",
		"amount":      1000000,
		"description": "Gaji bulan ini",
		"accountId":   bcaID,
		"occurredAt":  inCurrCycle,
		"source":      "manual",
	}, uuid.NewString())
	if incCurr.Status != http.StatusCreated {
		t.Fatalf("create income = %d: %s", incCurr.Status, incCurr.Raw)
	}

	xferCurr := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type":          "transfer",
		"amount":        300000,
		"description":   "Top up GoPay",
		"fromAccountId": bcaID,
		"toAccountId":   gopayID,
		"occurredAt":    inCurrCycle,
		"source":        "manual",
	}, uuid.NewString())
	if xferCurr.Status != http.StatusCreated {
		t.Fatalf("create transfer = %d: %s", xferCurr.Status, xferCurr.Raw)
	}

	callRaw := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		return rec
	}

	t.Run("current payday cycle expense CSV excludes voided, income, transfer, and prev cycle", func(t *testing.T) {
		rec := callRaw("/api/v1/transactions/export?period=this_month&type=expense&format=csv")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Export-Row-Count"); got != "2" {
			t.Fatalf("X-Export-Row-Count = %q, want 2", got)
		}
		wantSlug := currCycle.StartDate.In(loc).Format("2006-01-02") + "_" + currCycle.EndDate.AddDate(0, 0, -1).In(loc).Format("2006-01-02")
		if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "fisca-pengeluaran-"+wantSlug+".csv") {
			t.Errorf("Content-Disposition = %q, want slug %q", cd, wantSlug)
		}

		body := rec.Body.Bytes()
		if !bytes.HasPrefix(body, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatal("expected UTF-8 BOM")
		}
		records, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
		if err != nil {
			t.Fatalf("parse csv: %v", err)
		}
		if len(records) != 3 {
			t.Fatalf("csv rows = %d, want 3", len(records))
		}
		joined := rec.Body.String()
		if !strings.Contains(joined, "'=SUM(A1)") {
			t.Errorf("formula description not neutralized in CSV")
		}
		if strings.Contains(joined, "Salah input batal") || strings.Contains(joined, "Belanja siklus lalu") || strings.Contains(joined, "Gaji bulan ini") {
			t.Errorf("CSV leaked excluded rows: %s", joined)
		}
	})

	t.Run("last_month exports previous payday cycle", func(t *testing.T) {
		rec := callRaw("/api/v1/transactions/export?period=last_month&type=expense&format=csv")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("X-Export-Row-Count"); got != "1" {
			t.Fatalf("X-Export-Row-Count = %q, want 1", got)
		}
		if !strings.Contains(rec.Body.String(), "Belanja siklus lalu") {
			t.Errorf("expected previous cycle expense in CSV")
		}
	})

	t.Run("XLSX workbook excludes transfer from net totals and includes all cycle rows", func(t *testing.T) {
		rec := callRaw("/api/v1/transactions/export?period=this_month&format=xlsx")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Export-Row-Count"); got != "4" {
			t.Fatalf("X-Export-Row-Count = %q, want 4", got)
		}

		zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
		if err != nil {
			t.Fatalf("open xlsx zip: %v", err)
		}
		entries := map[string]string{}
		for _, f := range zr.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatalf("open %s: %v", f.Name, err)
			}
			raw, _ := io.ReadAll(rc)
			_ = rc.Close()
			dec := xml.NewDecoder(bytes.NewReader(raw))
			for {
				if _, err := dec.Token(); err != nil {
					if err == io.EOF {
						break
					}
					t.Fatalf("invalid xml in %s: %v", f.Name, err)
				}
			}
			entries[f.Name] = string(raw)
		}

		sheet1 := entries["xl/worksheets/sheet1.xml"]
		// TotalExpense = 45000 + 30000 = 75000; TotalIncome = 1000000; NetCashflow = 925000.
		for _, want := range []string{"Tanggal 16", "<v>75000</v>", "<v>1000000</v>", "<v>925000</v>", "<v>300000</v>"} {
			if !strings.Contains(sheet1, want) {
				t.Errorf("sheet1 missing %q", want)
			}
		}
		sheet2 := entries["xl/worksheets/sheet2.xml"]
		if !strings.Contains(sheet2, "BCA -&gt; GoPay") {
			t.Errorf("sheet2 missing transfer account pair BCA -> GoPay")
		}
	})

	t.Run("category and account filters narrow export", func(t *testing.T) {
		rec := callRaw("/api/v1/transactions/export?period=this_month&type=expense&format=csv&categoryId=" + cat2ID + "&accountId=" + gopayID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("X-Export-Row-Count"); got != "1" {
			t.Fatalf("filtered X-Export-Row-Count = %q, want 1", got)
		}
		if !strings.Contains(rec.Body.String(), "Ojek pagi") {
			t.Errorf("filtered CSV missing Ojek pagi")
		}
	})

	t.Run("invalid format and date range return 422", func(t *testing.T) {
		badFmt := env.call(token, http.MethodGet, "/api/v1/transactions/export?format=pdf", nil, "")
		if badFmt.Status != http.StatusUnprocessableEntity {
			t.Errorf("format=pdf status = %d, want 422", badFmt.Status)
		}
		badRange := env.call(token, http.MethodGet, "/api/v1/transactions/export?from=2026-12-12&to=2026-12-10", nil, "")
		if badRange.Status != http.StatusUnprocessableEntity {
			t.Errorf("inverted dates status = %d, want 422", badRange.Status)
		}
	})
}
