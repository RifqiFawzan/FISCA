package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestHeuristicIntentHandlesUserQuestions(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	now := time.Date(2026, time.December, 1, 9, 53, 0, 0, loc)

	cases := []struct {
		name       string
		input      string
		wantKind   string
		wantPeriod string
	}{
		{
			name:       "q1 spending increase reason",
			input:      "Mengapa pengeluaran bulan ini meningkat?",
			wantKind:   "spending_comparison",
			wantPeriod: "this_month",
		},
		{
			name:     "q2 unpaid invoices does not match bayar substring",
			input:    "Invoice mana yang belum dibayar?",
			wantKind: "unpaid_invoices",
		},
		{
			name:     "q2 unpaid bill phrasing",
			input:    "Tagihan mana yang belum lunas?",
			wantKind: "unpaid_invoices",
		},
		{
			name:     "q3 bank mutation stays unsupported unknown",
			input:    "Transaksi mana yang belum cocok dengan mutasi bank?",
			wantKind: "unknown",
		},
		{
			name:       "q4 next month cash flow forecast",
			input:      "Berapa estimasi cash flow bulan depan?",
			wantKind:   "cash_flow_forecast",
			wantPeriod: "next_month",
		},
		{
			name:     "q5 off-budget expenses",
			input:    "Pengeluaran mana yang tidak sesuai anggaran?",
			wantKind: "budget_status",
		},
		{
			name:     "paying bill transaction remains create_transaction",
			input:    "bayar tagihan listrik 200rb",
			wantKind: "create_transaction",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := heuristicIntent(tc.input, now)
			if got.Kind != tc.wantKind {
				t.Errorf("heuristicIntent(%q).Kind = %q, want %q", tc.input, got.Kind, tc.wantKind)
			}
			if tc.wantPeriod != "" && got.Period != tc.wantPeriod {
				t.Errorf("heuristicIntent(%q).Period = %q, want %q", tc.input, got.Period, tc.wantPeriod)
			}
		})
	}
}

func TestCardStatsDigestExtractsStoredStatistics(t *testing.T) {
	rawComp, _ := json.Marshal(Card{
		Type:  "spending_comparison",
		Title: "Perbandingan pengeluaran",
		Comparison: &SpendingComparisonDTO{
			Period:   PeriodDTO{Label: "Desember 2026"},
			Previous: PeriodDTO{Label: "November 2026"},
			Current:  SummaryDTO{Expense: 2100000},
			Prior:    SummaryDTO{Expense: 1500000},
			Delta:    SummaryDTO{Expense: 600000},
			Categories: []CategoryDeltaDTO{
				{Name: "Makan", Delta: 600000},
			},
		},
	})
	digest := cardStatsDigest(rawComp)
	for _, want := range []string{"Desember 2026", "2.100.000", "November 2026", "1.500.000", "+Rp600.000", "Makan"} {
		if !strings.Contains(digest, want) {
			t.Errorf("spending_comparison digest missing %q: %s", want, digest)
		}
	}

	rawForecast, _ := json.Marshal(Card{
		Type:  "cash_flow_forecast",
		Title: "Estimasi",
		Forecast: &CashFlowForecastDTO{
			Period:               PeriodDTO{Label: "Januari 2027"},
			MonthsAnalyzed:       3,
			BaselineIncome:       5000000,
			BaselineExpense:      2000000,
			ScheduledPayables:    350000,
			ScheduledReceivables: 2500000,
			EstimatedIncome:      7500000,
			EstimatedExpense:     2350000,
			EstimatedNet:         5150000,
		},
	})
	fcDigest := cardStatsDigest(rawForecast)
	for _, want := range []string{"Januari 2027", "7.500.000", "2.350.000", "+Rp5.150.000", "basis 3 bln"} {
		if !strings.Contains(fcDigest, want) {
			t.Errorf("cash_flow_forecast digest missing %q: %s", want, fcDigest)
		}
	}

	if got := cardStatsDigest([]byte("invalid-json")); got != "" {
		t.Errorf("expected empty digest for invalid json, got %q", got)
	}
}

func TestTextRepliesCarryStatsWithoutCardPrompt(t *testing.T) {
	catName := "Makan"
	dash := DashboardDTO{
		Period:  PeriodDTO{Label: "Desember 2026"},
		Summary: SummaryDTO{Income: 5000000, Expense: 2000000, Net: 3000000},
		TopCategories: []CategorySpendDTO{
			{Name: "Makan", Total: 1200000, Percent: 0.6},
		},
	}
	sumReply := formatSpendingSummaryReply(dash)
	if strings.Contains(strings.ToLower(sumReply), "kartu di bawah") {
		t.Errorf("summary reply should not reference hidden card: %s", sumReply)
	}
	if !strings.Contains(sumReply, "40%") || !strings.Contains(sumReply, "1.200.000") {
		t.Errorf("summary reply missing inline statistics: %s", sumReply)
	}

	largestReply := formatLargestTransactionsReply(LargestTransactionsDTO{
		Period: PeriodDTO{Label: "Desember 2026"},
		Items: []TransactionDTO{
			{Description: "Belanja Bahan", Amount: 450000, CategoryName: &catName, OccurredAt: "2026-12-01T10:00:00Z"},
		},
	})
	if !strings.Contains(largestReply, "Belanja Bahan") || !strings.Contains(largestReply, "450.000") {
		t.Errorf("largest reply missing inline item stats: %s", largestReply)
	}

	unusualReply := formatUnusualSpendingReply(UnusualSpendingDTO{
		Period:         PeriodDTO{Label: "Desember 2026"},
		SufficientData: true,
		MonthsAnalyzed: 3,
		Findings: []UnusualFinding{
			{CategoryName: "Makan", Message: "Naik 2.0x dari median"},
		},
	})
	if !strings.Contains(unusualReply, "Naik 2.0x dari median") {
		t.Errorf("unusual reply missing findings: %s", unusualReply)
	}

	searchReply := formatSearchReply(SearchResult{
		Filters: SearchFilters{Interpreted: "Filter kopi"},
		Items: []TransactionDTO{
			{Description: "Kopi Susu", Amount: 25000, OccurredAt: "2026-12-01T09:00:00Z"},
		},
	})
	if !strings.Contains(searchReply, "Kopi Susu") || !strings.Contains(searchReply, "25.000") {
		t.Errorf("search reply missing item stats: %s", searchReply)
	}
}

func TestScoreDeleteCandidates(t *testing.T) {
	items := []TransactionDTO{
		{ID: "fossil", Description: "Jam tangan fossil", Amount: 8000000, OccurredAt: "2026-12-01T10:00:00Z"},
		{ID: "dior", Description: "Beli tas dior bulan ini rupiah", Amount: 15000000, OccurredAt: "2026-12-01T09:00:00Z"},
		{ID: "nasgor", Description: "Makan nasgor", Amount: 15000, OccurredAt: "2026-11-27T12:00:00Z"},
	}

	got := scoreDeleteCandidates(items, "jam tangan fossil", 5)
	if len(got) != 1 || got[0].ID != "fossil" {
		t.Errorf("scoreDeleteCandidates(jam tangan fossil) = %+v, want [fossil]", got)
	}

	none := scoreDeleteCandidates(items, "sepeda", 5)
	if len(none) != 0 {
		t.Errorf("scoreDeleteCandidates(sepeda) = %+v, want empty slice", none)
	}
}

