package service

import (
	"strings"
	"testing"
	"time"

	"github.com/fisca-app/fisca/apps/api/internal/period"
)

func TestBuildFinancialHealth(t *testing.T) {
	loc := period.Location("Asia/Jakarta")

	t.Run("payday_16_strong_with_3_completed_cycles", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 14, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 16)
		accounts := []AccountDTO{
			{ID: "bca", Name: "BCA", Balance: 30_000_000},
			{ID: "cash", Name: "Cash", Balance: 6_000_000},
		}
		completed := []SummaryDTO{
			{Income: 12_000_000, Expense: 5_000_000, Net: 7_000_000},
			{Income: 10_000_000, Expense: 5_000_000, Net: 5_000_000},
			{Income: 11_000_000, Expense: 5_000_000, Net: 6_000_000},
		}
		current := SummaryDTO{Income: 12_000_000, Expense: 4_800_000, Net: 7_200_000}
		invoices := []InvoiceDTO{
			{Direction: "payable", Status: "unpaid", DueDate: "2026-12-20", Amount: 2_200_000},
		}

		got := buildFinancialHealth(cycle, 16, accounts, current, completed, invoices, now, loc)
		if got.PaydayDay != 16 || got.OverallStatus != "strong" || !got.SufficientData || got.CompletedCycles != 3 {
			t.Fatalf("unexpected header: payday=%d status=%q sufficient=%v cycles=%d",
				got.PaydayDay, got.OverallStatus, got.SufficientData, got.CompletedCycles)
		}
		if got.EmergencyFund.LiquidBalance != 36_000_000 || got.EmergencyFund.AverageMonthlyExpense != 5_000_000 {
			t.Fatalf("emergency fund amounts = (%d, %d)", got.EmergencyFund.LiquidBalance, got.EmergencyFund.AverageMonthlyExpense)
		}
		if got.EmergencyFund.RunwayMonths == nil || *got.EmergencyFund.RunwayMonths != 7.2 {
			t.Fatalf("runwayMonths = %v, want 7.2", got.EmergencyFund.RunwayMonths)
		}
		if got.EmergencyFund.RecommendedFund != 30_000_000 || got.EmergencyFund.Shortfall != 0 || got.EmergencyFund.Status != "strong" {
			t.Fatalf("emergency fund = %+v", got.EmergencyFund)
		}
		if got.DebtRatio.DebtToIncomeRatio == nil || *got.DebtRatio.DebtToIncomeRatio != 0.2 || got.DebtRatio.Status != "healthy" {
			t.Fatalf("debtRatio = %+v", got.DebtRatio)
		}
		if got.SavingsRate.Rate == nil || *got.SavingsRate.Rate != 0.6 || got.SavingsRate.Status != "healthy" {
			t.Fatalf("savingsRate = %+v", got.SavingsRate)
		}
		assertCleanHealthNotes(t, got)
	})

	t.Run("active_cycle_counting", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 1)
		accounts := []AccountDTO{{Balance: 12_000_000}}
		current := SummaryDTO{Income: 10_000_000, Expense: 2_000_000, Net: 8_000_000}

		oneActive := buildFinancialHealth(cycle, 1, accounts, current, []SummaryDTO{
			{Income: 10_000_000, Expense: 4_000_000},
			{Income: 0, Expense: 0},
			{Income: 0, Expense: 0},
		}, nil, now, loc)
		if oneActive.CompletedCycles != 1 || oneActive.SufficientData {
			t.Fatalf("oneActive cycles=%d sufficient=%v, want 1 / false", oneActive.CompletedCycles, oneActive.SufficientData)
		}
		if oneActive.EmergencyFund.AverageMonthlyExpense != 4_000_000 || oneActive.DebtRatio.AverageMonthlyIncome != 10_000_000 {
			t.Fatalf("oneActive averages = (exp %d, inc %d), want (4000000, 10000000)",
				oneActive.EmergencyFund.AverageMonthlyExpense, oneActive.DebtRatio.AverageMonthlyIncome)
		}

		threeActiveWithZeroIncome := buildFinancialHealth(cycle, 1, accounts, current, []SummaryDTO{
			{Income: 0, Expense: 6_000_000},
			{Income: 9_000_000, Expense: 3_000_000},
			{Income: 9_000_000, Expense: 3_000_000},
		}, nil, now, loc)
		if threeActiveWithZeroIncome.CompletedCycles != 3 || !threeActiveWithZeroIncome.SufficientData {
			t.Fatalf("threeActive cycles=%d sufficient=%v, want 3 / true", threeActiveWithZeroIncome.CompletedCycles, threeActiveWithZeroIncome.SufficientData)
		}
		if threeActiveWithZeroIncome.EmergencyFund.AverageMonthlyExpense != 4_000_000 || threeActiveWithZeroIncome.DebtRatio.AverageMonthlyIncome != 6_000_000 {
			t.Fatalf("threeActive averages = (exp %d, inc %d), want (4000000, 6000000)",
				threeActiveWithZeroIncome.EmergencyFund.AverageMonthlyExpense, threeActiveWithZeroIncome.DebtRatio.AverageMonthlyIncome)
		}
	})

	t.Run("brand_new_user_mid_cycle_projects_expense_only", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 1) // Dec 1..31: 31 totalDays, 11 elapsed
		accounts := []AccountDTO{{Balance: 9_300_000}}
		current := SummaryDTO{Income: 8_000_000, Expense: 1_100_000, Net: 6_900_000}

		got := buildFinancialHealth(cycle, 1, accounts, current, make([]SummaryDTO, 3), nil, now, loc)
		if got.SufficientData || got.CompletedCycles != 0 {
			t.Fatalf("sufficient=%v cycles=%d, want false / 0", got.SufficientData, got.CompletedCycles)
		}
		if got.EmergencyFund.ExpenseBasis != "current_cycle_projected" || got.EmergencyFund.AverageMonthlyExpense != 3_100_000 {
			t.Fatalf("expense basis/avg = (%q, %d), want (current_cycle_projected, 3100000)",
				got.EmergencyFund.ExpenseBasis, got.EmergencyFund.AverageMonthlyExpense)
		}
		if got.EmergencyFund.RunwayMonths == nil || *got.EmergencyFund.RunwayMonths != 3.0 || got.EmergencyFund.Status != "adequate" {
			t.Fatalf("runway = %v status=%q, want 3.0 / adequate", got.EmergencyFund.RunwayMonths, got.EmergencyFund.Status)
		}
		if got.DebtRatio.IncomeBasis != "current_cycle" || got.DebtRatio.AverageMonthlyIncome != 8_000_000 {
			t.Fatalf("income basis/avg = (%q, %d), want (current_cycle, 8000000)",
				got.DebtRatio.IncomeBasis, got.DebtRatio.AverageMonthlyIncome)
		}
		assertCleanHealthNotes(t, got)
	})

	t.Run("completely_empty_user", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 1)

		got := buildFinancialHealth(cycle, 1, nil, SummaryDTO{}, make([]SummaryDTO, 3), nil, now, loc)
		if got.OverallStatus != "insufficient_data" || got.SufficientData {
			t.Fatalf("overall=%q sufficient=%v, want insufficient_data / false", got.OverallStatus, got.SufficientData)
		}
		if got.EmergencyFund.RunwayMonths != nil || got.EmergencyFund.Status != "no_data" {
			t.Fatalf("emergency = %+v, want nil runway / no_data", got.EmergencyFund)
		}
		if got.DebtRatio.DebtToIncomeRatio != nil || got.DebtRatio.Status != "no_data" {
			t.Fatalf("debt = %+v, want nil ratio / no_data", got.DebtRatio)
		}
		if got.SavingsRate.Rate != nil || got.SavingsRate.Status != "no_income" {
			t.Fatalf("savings = %+v, want nil rate / no_income", got.SavingsRate)
		}
		assertCleanHealthNotes(t, got)
	})

	t.Run("overdrawn_negative_balance", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 1)
		accounts := []AccountDTO{{Balance: -200_000}}
		completed := []SummaryDTO{
			{Income: 5_000_000, Expense: 2_000_000},
			{Income: 5_000_000, Expense: 2_000_000},
		}
		current := SummaryDTO{Income: 5_000_000, Expense: 1_000_000, Net: 4_000_000}

		got := buildFinancialHealth(cycle, 1, accounts, current, completed, nil, now, loc)
		if got.EmergencyFund.RunwayMonths == nil || *got.EmergencyFund.RunwayMonths != 0.0 {
			t.Fatalf("runwayMonths = %v, want 0.0", got.EmergencyFund.RunwayMonths)
		}
		if got.EmergencyFund.RecommendedFund != 12_000_000 || got.EmergencyFund.Shortfall != 12_200_000 {
			t.Fatalf("recommended=%d shortfall=%d, want 12000000 / 12200000",
				got.EmergencyFund.RecommendedFund, got.EmergencyFund.Shortfall)
		}
		if got.EmergencyFund.Status != "critical" || got.OverallStatus != "critical" {
			t.Fatalf("statuses = (ef %q, overall %q), want critical", got.EmergencyFund.Status, got.OverallStatus)
		}
	})

	t.Run("unpaid_payables_with_zero_income", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 1)
		accounts := []AccountDTO{{Balance: 10_000_000}}
		completed := []SummaryDTO{{Income: 0, Expense: 1_000_000}}
		current := SummaryDTO{Income: 0, Expense: 500_000, Net: -500_000}
		invoices := []InvoiceDTO{
			{Direction: "payable", Status: "unpaid", DueDate: "2026-12-20", Amount: 1_000_000},
		}

		got := buildFinancialHealth(cycle, 1, accounts, current, completed, invoices, now, loc)
		if got.DebtRatio.DebtToIncomeRatio != nil || got.DebtRatio.Status != "no_income" {
			t.Fatalf("debt = %+v, want nil ratio / no_income", got.DebtRatio)
		}
		if got.OverallStatus != "critical" {
			t.Fatalf("overall = %q, want critical", got.OverallStatus)
		}
	})

	t.Run("invoice_filtering_and_due_buckets", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 16) // endDate = 2026-12-16
		accounts := []AccountDTO{{Balance: 15_000_000}}
		completed := []SummaryDTO{
			{Income: 10_000_000, Expense: 4_000_000},
			{Income: 10_000_000, Expense: 4_000_000},
		}
		invoices := []InvoiceDTO{
			{Direction: "payable", Status: "unpaid", DueDate: "2026-12-09", Amount: 500_000},
			{Direction: "payable", Status: "unpaid", DueDate: "2026-12-14", Amount: 700_000},
			{Direction: "payable", Status: "unpaid", DueDate: "2026-12-20", Amount: 900_000},
			{Direction: "payable", Status: "paid", DueDate: "2026-12-10", Amount: 300_000},
			{Direction: "payable", Status: "cancelled", DueDate: "2026-12-10", Amount: 200_000},
			{Direction: "receivable", Status: "unpaid", DueDate: "2026-12-05", Amount: 4_000_000},
		}

		got := buildFinancialHealth(cycle, 16, accounts, SummaryDTO{}, completed, invoices, now, loc)
		dr := got.DebtRatio
		if dr.TotalUnpaidPayables != 2_100_000 || dr.CurrentCyclePayables != 1_200_000 || dr.OverduePayables != 500_000 {
			t.Fatalf("payables = (total %d, cycle %d, overdue %d), want (2100000, 1200000, 500000)",
				dr.TotalUnpaidPayables, dr.CurrentCyclePayables, dr.OverduePayables)
		}
		if dr.UnpaidPayableCount != 3 || dr.OverduePayableCount != 1 {
			t.Fatalf("counts = (unpaid %d, overdue %d), want (3, 1)", dr.UnpaidPayableCount, dr.OverduePayableCount)
		}
	})

	t.Run("threshold_boundaries_and_rounding", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 1)
		today := midnightIn(now, loc)
		cycleEnd := midnightIn(cycle.EndDate, loc)

		efRoundUp := computeEmergencyFund(2_999_900, 0, 1_000_000, 1, 31, 11)
		if efRoundUp.RunwayMonths == nil || *efRoundUp.RunwayMonths != 3.0 || efRoundUp.Status != "adequate" {
			t.Fatalf("round-up runway = %v status=%q, want 3.0 / adequate", efRoundUp.RunwayMonths, efRoundUp.Status)
		}
		efTiny := computeEmergencyFund(1_000, 0, 10_000_000, 1, 31, 11)
		if efTiny.RunwayMonths == nil || *efTiny.RunwayMonths != 0.01 || efTiny.Status != "critical" {
			t.Fatalf("tiny runway = %v status=%q, want 0.01 / critical", efTiny.RunwayMonths, efTiny.Status)
		}
		efSubTenth := computeEmergencyFund(450_000, 0, 10_000_000, 1, 31, 11)
		if efSubTenth.RunwayMonths == nil || *efSubTenth.RunwayMonths != 0.05 || efSubTenth.Status != "critical" {
			t.Fatalf("sub-tenth runway = %v status=%q, want 0.05 / critical", efSubTenth.RunwayMonths, efSubTenth.Status)
		}

		drHealthy := computeDebtRatio(0, 1_000_000, 1, []InvoiceDTO{{Direction: "payable", Status: "unpaid", DueDate: "2026-12-20", Amount: 300_000}}, today, cycleEnd, loc)
		if drHealthy.DebtToIncomeRatio == nil || *drHealthy.DebtToIncomeRatio != 0.30 || drHealthy.Status != "healthy" {
			t.Fatalf("DTI 0.30 = %+v", drHealthy)
		}
		drCaution := computeDebtRatio(0, 1_000_000, 1, []InvoiceDTO{{Direction: "payable", Status: "unpaid", DueDate: "2026-12-20", Amount: 301_000}}, today, cycleEnd, loc)
		if drCaution.DebtToIncomeRatio == nil || *drCaution.DebtToIncomeRatio != 0.301 || drCaution.Status != "caution" {
			t.Fatalf("DTI 0.301 = %+v", drCaution)
		}
		drHigh := computeDebtRatio(0, 1_000_000, 1, []InvoiceDTO{{Direction: "payable", Status: "unpaid", DueDate: "2026-12-20", Amount: 451_000}}, today, cycleEnd, loc)
		if drHigh.DebtToIncomeRatio == nil || *drHigh.DebtToIncomeRatio != 0.451 || drHigh.Status != "high" {
			t.Fatalf("DTI 0.451 = %+v", drHigh)
		}
		drTiny := computeDebtRatio(0, 100_000_000, 1, []InvoiceDTO{{Direction: "payable", Status: "unpaid", DueDate: "2026-12-20", Amount: 1}}, today, cycleEnd, loc)
		if drTiny.DebtToIncomeRatio == nil || *drTiny.DebtToIncomeRatio != 0.001 || drTiny.Status != "healthy" {
			t.Fatalf("DTI tiny = %+v, want 0.001 / healthy", drTiny)
		}

		srDeficit := computeSavingsRate(SummaryDTO{Income: 1_000_000, Expense: 1_010_000, Net: -10_000})
		srLow := computeSavingsRate(SummaryDTO{Income: 1_000_000, Expense: 901_000, Net: 99_000})
		srMod := computeSavingsRate(SummaryDTO{Income: 1_000_000, Expense: 850_000, Net: 150_000})
		srHealthy := computeSavingsRate(SummaryDTO{Income: 1_000_000, Expense: 800_000, Net: 200_000})
		if srDeficit.Status != "deficit" || srLow.Status != "low" || srMod.Status != "moderate" || srHealthy.Status != "healthy" {
			t.Fatalf("savings statuses = (%q, %q, %q, %q)", srDeficit.Status, srLow.Status, srMod.Status, srHealthy.Status)
		}
	})
}

func assertCleanHealthNotes(t *testing.T, dto FinancialHealthDTO) {
	t.Helper()
	if dto.Assumptions == nil || dto.Limitations == nil {
		t.Fatalf("assumptions and limitations must be non-nil slices")
	}
	checkNoEmDash := func(label, s string) {
		if strings.Contains(s, "\u2014") || strings.Contains(s, "--") {
			t.Errorf("%s contains forbidden dash: %q", label, s)
		}
	}
	checkNoEmDash("period.label", dto.Period.Label)
	for _, a := range dto.Assumptions {
		checkNoEmDash("assumption", a)
	}
	for _, l := range dto.Limitations {
		checkNoEmDash("limitation", l)
	}
}
