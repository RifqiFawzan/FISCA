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

func TestNeedsFinancialContext(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{text: "catat kopi 18rb", want: false},
		{text: "mengapa pengeluaran naik", want: true},
		{text: "apakah kopi 18rb mahal", want: true},
		{text: "catat kopi 18rb?", want: true},
	}
	for _, test := range tests {
		if got := needsFinancialContext(test.text); got != test.want {
			t.Errorf("needsFinancialContext(%q) = %v, want %v", test.text, got, test.want)
		}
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

// A question or hypothetical must never be classified as a transaction, even on
// the offline fallback path (PRD §22.3).
func TestHeuristicIntentRejectsSpeculativeQuestions(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	now := time.Date(2026, time.December, 1, 9, 53, 0, 0, loc)

	for _, input := range []string{
		"kalau beli hp 5jt bulan depan gimana?",
		"apakah makan 4 kali dengan total 80 ribu boros?",
		"kalau nabung 1jt bulan depan gimana?",
	} {
		got := heuristicIntent(input, now)
		if got.Kind == "create_transaction" {
			t.Errorf("heuristicIntent(%q).Kind = create_transaction, want not create", input)
		}
	}
}

func TestIsSpeculativeQuestion(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"kalau beli hp 5jt bulan depan gimana?", true},
		{"apakah makan 80rb boros?", true},
		{"beli hp 5jt bulan depan", false},
		{"catat makan siang 25rb", false},
	}
	for _, tc := range cases {
		if got := isSpeculativeQuestion(strings.ToLower(tc.text)); got != tc.want {
			t.Errorf("isSpeculativeQuestion(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestIsUpcomingSpendingAdvice(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{"beri saya saran pengeluaran untuk 7 hari ke depan", true},
		{"batas belanja seminggu mendatang berapa", true},
		{"pengeluaran 7 hari terakhir", false},
		{"saran pengeluaran bulan depan", false},
	}
	for _, test := range tests {
		if got := isUpcomingSpendingAdvice(test.text); got != test.want {
			t.Errorf("isUpcomingSpendingAdvice(%q) = %v, want %v", test.text, got, test.want)
		}
	}
}

func TestWeeklySpendingAllowance(t *testing.T) {
	tests := []struct {
		name        string
		remaining   int64
		reserved    int64
		daysLeft    int
		daysCovered int
		wantTotal   int64
		wantDaily   int64
	}{
		{name: "reserve bills before dividing remaining budget", remaining: 1_000_000, reserved: 300_000, daysLeft: 20, daysCovered: 7, wantTotal: 245_000, wantDaily: 35_000},
		{name: "commitments exceed remaining budget", remaining: 200_000, reserved: 300_000, daysLeft: 20, daysCovered: 7, wantTotal: 0, wantDaily: 0},
		{name: "month ends within seven days", remaining: 600_000, reserved: 100_000, daysLeft: 5, daysCovered: 7, wantTotal: 500_000, wantDaily: 100_000},
		{name: "no budget remaining", remaining: 0, reserved: 0, daysLeft: 20, daysCovered: 7, wantTotal: 0, wantDaily: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			total, daily := weeklySpendingAllowance(test.remaining, test.reserved, test.daysLeft, test.daysCovered)
			if total != test.wantTotal || daily != test.wantDaily {
				t.Errorf("weeklySpendingAllowance() = (%d, %d), want (%d, %d)", total, daily, test.wantTotal, test.wantDaily)
			}
		})
	}
}

// The model's amount wins once it names one; the raw text only fills the gap
// when the model returned 0.
func TestResolveCreateAmount(t *testing.T) {
	cases := []struct {
		name     string
		aiAmount int64
		text     string
		want     int64
		ask      bool
	}{
		{name: "context amount ignored", aiAmount: 18000, text: "beli kopi 18rb, sisa uang 200rb", want: 18000},
		{name: "tax deduction ignored", aiAmount: 5000000, text: "gaji 5jt masuk, potong pajak 250rb", want: 5000000},
		{name: "change ignored", aiAmount: 25000, text: "makan 25rb kembalian 5rb", want: 25000},
		{name: "text fills when model has none", aiAmount: 0, text: "beli kopi 18rb", want: 18000},
		{name: "single conflicting figure asks", aiAmount: 15000, text: "beli kopi 18rb", want: 15000, ask: true},
		{name: "model amount kept when no figure", aiAmount: 18000, text: "beli kopi", want: 18000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ask := resolveCreateAmount(tc.aiAmount, tc.text)
			if got != tc.want || ask != tc.ask {
				t.Errorf("resolveCreateAmount(%d, %q) = (%d, %v), want (%d, %v)", tc.aiAmount, tc.text, got, ask, tc.want, tc.ask)
			}
		})
	}
}

// Confidence below the threshold must ask, not write.
func TestNeedsCreateConfirmation(t *testing.T) {
	if !needsCreateConfirmation(0.0) {
		t.Error("0.0 confidence must require confirmation")
	}
	if !needsCreateConfirmation(0.3) {
		t.Error("0.3 confidence must require confirmation")
	}
	if needsCreateConfirmation(0.8) {
		t.Error("0.8 confidence must not require confirmation")
	}
	// The heuristic runs deterministic keyword matching and must stay above the
	// threshold so clear commands still record without a confirmation round-trip.
	intent := heuristicIntent("catat makan siang 25rb", time.Now())
	if needsCreateConfirmation(intent.Confidence) {
		t.Errorf("heuristic confidence %v unexpectedly below threshold", intent.Confidence)
	}
}

func TestResolveQueryPeriodOverridesWrongModelRange(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	now := time.Date(2026, time.December, 10, 15, 0, 0, 0, loc)

	cases := []struct {
		name          string
		text          string
		kind          string
		modelPeriod   string
		wantPeriod    string
		wantAmbiguous bool
	}{
		{
			name:        "kemarin overrides wrong 7d",
			text:        "pengeluaran kemarin berapa?",
			kind:        "spending_summary",
			modelPeriod: "7d",
			wantPeriod:  "2026-12-09",
		},
		{
			name:        "kemarin lusa overrides wrong 7d",
			text:        "pengeluaran kemarin lusa",
			kind:        "spending_summary",
			modelPeriod: "7d",
			wantPeriod:  "2026-12-08",
		},
		{
			name:        "minggu lalu overrides wrong 7d",
			text:        "pengeluaran minggu lalu",
			kind:        "spending_summary",
			modelPeriod: "7d",
			wantPeriod:  "2026-11-30..2026-12-06",
		},
		{
			name:          "jumat depan triggers ambiguous",
			text:          "pengeluaran jumat depan berapa?",
			kind:          "spending_summary",
			modelPeriod:   "",
			wantPeriod:    "",
			wantAmbiguous: true,
		},
		{
			name:        "spending_comparison keeps monthly modelPeriod",
			text:        "mengapa pengeluaran bulan ini meningkat dibanding bulan lalu?",
			kind:        "spending_comparison",
			modelPeriod: "this_month",
			wantPeriod:  "this_month",
		},
		{
			name:        "consultation does not trigger ambiguous period",
			text:        "mengapa uang habis akhir bulan?",
			kind:        "consultation",
			modelPeriod: "",
			wantPeriod:  "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ambiguous := resolveQueryPeriod(tc.text, tc.kind, tc.modelPeriod, now, loc)
			if ambiguous != tc.wantAmbiguous || got != tc.wantPeriod {
				t.Errorf("resolveQueryPeriod(%q, %q, %q) = (%q, %v), want (%q, %v)",
					tc.text, tc.kind, tc.modelPeriod, got, ambiguous, tc.wantPeriod, tc.wantAmbiguous)
			}
		})
	}
}
