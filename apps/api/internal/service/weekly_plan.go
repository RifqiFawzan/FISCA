package service

import (
	"time"
)

// WeeklySpendingPlanDTO carries a budget-backed spending pace for the rest of
// the current month. It is absent when there is no active monthly budget.
type WeeklySpendingPlanDTO struct {
	Days                 int   `json:"days"`
	DaysRemainingInMonth int   `json:"daysRemainingInMonth"`
	BudgetRemaining      int64 `json:"budgetRemaining"`
	ReservedPayables     int64 `json:"reservedPayables"`
	SuggestedTotal       int64 `json:"suggestedTotal"`
	SuggestedDaily       int64 `json:"suggestedDaily"`
}

func buildWeeklySpendingPlan(budget *BudgetDTO, invoices []InvoiceDTO, now time.Time, loc *time.Location) *WeeklySpendingPlanDTO {
	if budget == nil {
		return nil
	}
	localNow := now.In(loc)
	daysRemaining := time.Date(localNow.Year(), localNow.Month()+1, 0, 0, 0, 0, 0, loc).Day() - localNow.Day() + 1
	if daysRemaining < 1 {
		daysRemaining = 1
	}

	var reservedPayables int64
	for _, invoice := range invoices {
		if invoice.Direction == "payable" && invoice.DaysUntilDue <= daysRemaining {
			reservedPayables += invoice.Amount
		}
	}
	days := min(7, daysRemaining)
	total, daily := weeklySpendingAllowance(budget.Remaining, reservedPayables, daysRemaining, days)
	return &WeeklySpendingPlanDTO{
		Days:                 days,
		DaysRemainingInMonth: daysRemaining,
		BudgetRemaining:      budget.Remaining,
		ReservedPayables:     reservedPayables,
		SuggestedTotal:       total,
		SuggestedDaily:       daily,
	}
}

func weeklySpendingAllowance(remainingBudget, reservedPayables int64, daysRemaining, daysCovered int) (int64, int64) {
	if remainingBudget <= 0 || daysRemaining <= 0 || daysCovered <= 0 {
		return 0, 0
	}
	discretionary := remainingBudget - reservedPayables
	if discretionary <= 0 {
		return 0, 0
	}
	if daysCovered > daysRemaining {
		daysCovered = daysRemaining
	}
	days := int64(daysRemaining)
	covered := int64(daysCovered)
	daily := discretionary / days
	total := daily*covered + (discretionary%days)*covered/days
	return total, daily
}
