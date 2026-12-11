package service

import (
	"testing"
	"time"

	"github.com/fisca-app/fisca/apps/api/internal/period"
)

func TestBuildWeeklySpendingPlanReservesUnpaidPayables(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 6, 12, 0, 0, 0, loc)
	budget := &BudgetDTO{Remaining: 1_000_000}
	invoices := []InvoiceDTO{
		{Direction: "payable", DaysUntilDue: 3, Amount: 200_000},
		{Direction: "payable", DaysUntilDue: 30, Amount: 500_000},
		{Direction: "receivable", DaysUntilDue: 2, Amount: 300_000},
	}

	got := buildWeeklySpendingPlan(budget, invoices, period.CurrentMonth(loc, now), now, loc)
	if got == nil {
		t.Fatal("weekly plan is nil")
	}
	if got.Days != 7 || got.DaysRemainingInMonth != 26 {
		t.Fatalf("plan days = %d/%d, want 7/26", got.Days, got.DaysRemainingInMonth)
	}
	if got.ReservedPayables != 200_000 {
		t.Fatalf("reserved payables = %d, want 200000", got.ReservedPayables)
	}
	if got.SuggestedTotal != 215_384 || got.SuggestedDaily != 30_769 {
		t.Fatalf("suggested = %d total, %d daily", got.SuggestedTotal, got.SuggestedDaily)
	}
}

func TestBuildWeeklySpendingPlanStopsAtMonthEnd(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 29, 12, 0, 0, 0, loc)

	got := buildWeeklySpendingPlan(&BudgetDTO{Remaining: 300_000}, nil, period.CurrentMonth(loc, now), now, loc)
	if got == nil {
		t.Fatal("weekly plan is nil")
	}
	if got.Days != 3 || got.DaysRemainingInMonth != 3 {
		t.Fatalf("plan days = %d/%d, want 3/3", got.Days, got.DaysRemainingInMonth)
	}
	if got.SuggestedTotal != 300_000 || got.SuggestedDaily != 100_000 {
		t.Fatalf("suggested = %d total, %d daily, want 300000/100000", got.SuggestedTotal, got.SuggestedDaily)
	}
}

func TestBuildWeeklySpendingPlanFollowsPaydayCycle(t *testing.T) {
	loc := period.Location("Asia/Jakarta")
	now := time.Date(2026, time.December, 11, 12, 0, 0, 0, loc)
	cycle := period.CurrentCycle(loc, now, 16)

	got := buildWeeklySpendingPlan(&BudgetDTO{Remaining: 500_000}, nil, cycle, now, loc)
	if got == nil {
		t.Fatal("weekly plan is nil")
	}
	if got.Days != 5 || got.DaysRemainingInMonth != 5 {
		t.Fatalf("plan days = %d/%d, want 5/5 (11..15 Dec before payday 16)", got.Days, got.DaysRemainingInMonth)
	}
	if got.SuggestedTotal != 500_000 || got.SuggestedDaily != 100_000 {
		t.Fatalf("suggested = %d/%d, want 500000/100000", got.SuggestedTotal, got.SuggestedDaily)
	}
}

func TestBuildWeeklySpendingPlanRequiresBudget(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	if got := buildWeeklySpendingPlan(nil, nil, period.Range{}, time.Now(), loc); got != nil {
		t.Fatalf("plan without budget = %+v, want nil", got)
	}
}
