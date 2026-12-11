package service

import (
	"testing"
	"time"

	"github.com/fisca-app/fisca/apps/api/internal/period"
)

func TestBuildBurnRatePaydayCycleAndStatuses(t *testing.T) {
	loc := period.Location("Asia/Jakarta")

	t.Run("payday_16_safe_with_payables", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 14, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 16) // 2026-11-16..2026-12-15 (30 days)
		accounts := []AccountDTO{
			{ID: "bca", Name: "BCA", Balance: 2_500_000},
			{ID: "cash", Name: "Cash", Balance: 500_000},
		}
		invoices := []InvoiceDTO{
			{Direction: "payable", Status: "unpaid", DueDate: "2026-12-14", Amount: 500_000},
			{Direction: "payable", Status: "unpaid", DueDate: "2026-12-16", Amount: 900_000},
			{Direction: "receivable", Status: "unpaid", DueDate: "2026-12-12", Amount: 400_000},
		}

		got := buildBurnRate(cycle, 16, accounts, 2_600_000, invoices, now, loc)
		if got.PaydayDay != 16 || got.NextPaydayDate != "2026-12-16" {
			t.Fatalf("payday metadata = (%d, %q), want (16, 2026-12-16)", got.PaydayDay, got.NextPaydayDate)
		}
		if got.TotalDays != 30 || got.DaysElapsed != 26 || got.DaysRemaining != 4 {
			t.Fatalf("days = total %d elapsed %d rem %d, want 30/26/4", got.TotalDays, got.DaysElapsed, got.DaysRemaining)
		}
		if got.CurrentBalance != 3_000_000 || got.ScheduledPayables != 500_000 {
			t.Fatalf("balance/payables = (%d, %d), want (3000000, 500000)", got.CurrentBalance, got.ScheduledPayables)
		}
		if got.DailyBurnRate != 100_000 {
			t.Fatalf("dailyBurnRate = %d, want 100000", got.DailyBurnRate)
		}
		if got.ProjectedRemainingExpense != 400_000 || got.ProjectedEndBalance != 2_100_000 {
			t.Fatalf("projection = (rem %d, end %d), want (400000, 2100000)", got.ProjectedRemainingExpense, got.ProjectedEndBalance)
		}
		if got.SafeDailySpend != 625_000 {
			t.Fatalf("safeDailySpend = %d, want 625000", got.SafeDailySpend)
		}
		if got.Status != "safe" {
			t.Errorf("status = %q, want safe", got.Status)
		}
		if got.DaysUntilDepletion == nil || *got.DaysUntilDepletion != 30 || got.EstimatedDepletionDate == nil || *got.EstimatedDepletionDate != "2027-01-10" {
			t.Errorf("depletion = (%v, %v), want (30, 2027-01-10)", got.DaysUntilDepletion, got.EstimatedDepletionDate)
		}
	})

	t.Run("tight_when_end_balance_under_3x_burn", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 1) // Dec 1..31 (31 days, 11 elapsed, 20 remaining)
		accounts := []AccountDTO{{Balance: 2_200_000}}
		got := buildBurnRate(cycle, 1, accounts, 1_100_000, nil, now, loc)
		if got.DailyBurnRate != 100_000 || got.ProjectedEndBalance != 200_000 {
			t.Fatalf("got burn=%d end=%d, want 100000 / 200000", got.DailyBurnRate, got.ProjectedEndBalance)
		}
		if got.Status != "tight" {
			t.Errorf("status = %q, want tight", got.Status)
		}
	})

	t.Run("deficit_and_zero_balance", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, now, 1)
		accounts := []AccountDTO{{Balance: 500_000}}
		got := buildBurnRate(cycle, 1, accounts, 1_100_000, nil, now, loc)
		if got.Status != "deficit" || got.ProjectedEndBalance >= 0 {
			t.Errorf("status/end = (%q, %d), want deficit and <0", got.Status, got.ProjectedEndBalance)
		}

		zeroBal := buildBurnRate(cycle, 1, []AccountDTO{{Balance: -50_000}}, 1_100_000, nil, now, loc)
		if zeroBal.Status != "deficit" || zeroBal.SafeDailySpend != 0 {
			t.Errorf("zeroBal = %+v, want deficit and safeDailySpend=0", zeroBal)
		}
		if zeroBal.DaysUntilDepletion == nil || *zeroBal.DaysUntilDepletion != 0 || zeroBal.EstimatedDepletionDate == nil || *zeroBal.EstimatedDepletionDate != "2026-12-11" {
			t.Errorf("zeroBal depletion = (%v, %v), want (0, 2026-12-11)", zeroBal.DaysUntilDepletion, zeroBal.EstimatedDepletionDate)
		}
	})

	t.Run("no_spend_and_cycle_edges", func(t *testing.T) {
		firstDay := time.Date(2026, time.December, 16, 8, 0, 0, 0, loc)
		cycle := period.CurrentCycle(loc, firstDay, 16)
		noSpend := buildBurnRate(cycle, 16, []AccountDTO{{Balance: 4_000_000}}, 0, nil, firstDay, loc)
		if noSpend.Status != "no_spend" || noSpend.DaysElapsed != 1 || noSpend.DaysUntilDepletion != nil || noSpend.EstimatedDepletionDate != nil {
			t.Errorf("noSpend = %+v", noSpend)
		}

		lastDay := time.Date(2027, time.January, 15, 22, 0, 0, 0, loc)
		last := buildBurnRate(cycle, 16, []AccountDTO{{Balance: 1_000_000}}, 3_100_000, nil, lastDay, loc)
		if last.DaysRemaining != 0 || last.DaysElapsed != 31 || last.SafeDailySpend != 1_000_000 {
			t.Errorf("last day = elapsed %d rem %d safeDaily %d, want 31/0/1000000", last.DaysElapsed, last.DaysRemaining, last.SafeDailySpend)
		}
	})
}
