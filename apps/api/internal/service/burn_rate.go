package service

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

// BurnRateDTO estimates daily cash burn and projected cycle-end balance
// from active ledger totals and unpaid payables due before the next cycle.
type BurnRateDTO struct {
	Period                    PeriodDTO `json:"period"`
	PaydayDay                 int       `json:"paydayDay"`
	NextPaydayDate            string    `json:"nextPaydayDate"`
	TotalDays                 int       `json:"totalDays"`
	DaysElapsed               int       `json:"daysElapsed"`
	DaysRemaining             int       `json:"daysRemaining"`
	CurrentBalance            int64     `json:"currentBalance"`
	PeriodExpense             int64     `json:"periodExpense"`
	ScheduledPayables         int64     `json:"scheduledPayables"`
	DailyBurnRate             int64     `json:"dailyBurnRate"`
	SafeDailySpend            int64     `json:"safeDailySpend"`
	ProjectedRemainingExpense int64     `json:"projectedRemainingExpense"`
	ProjectedEndBalance       int64     `json:"projectedEndBalance"`
	DaysUntilDepletion        *int      `json:"daysUntilDepletion"`
	EstimatedDepletionDate    *string   `json:"estimatedDepletionDate"`
	Status                    string    `json:"status"`
	BasisNote                 string    `json:"basisNote"`
}

func calendarDaysBetween(from, to time.Time) int {
	return int(math.Round(to.Sub(from).Hours() / 24))
}

func shortIndoDate(d time.Time) string {
	months := [...]string{
		"Jan", "Feb", "Mar", "Apr", "Mei", "Jun",
		"Jul", "Agu", "Sep", "Okt", "Nov", "Des",
	}
	m := d.Month()
	if m < time.January || m > time.December {
		return d.Format("2006-01-02")
	}
	return fmt.Sprintf("%d %s %d", d.Day(), months[m-1], d.Year())
}

func buildBurnRate(
	cycle period.Range,
	paydayDay int,
	accounts []AccountDTO,
	periodExpense int64,
	unpaidPayables []InvoiceDTO,
	now time.Time,
	loc *time.Location,
) *BurnRateDTO {
	if loc == nil {
		loc = period.Location("")
	}
	paydayDay = period.NormalizePayday(paydayDay)

	startDate := cycle.StartDate.In(loc)
	startDate = time.Date(startDate.Year(), startDate.Month(), startDate.Day(), 0, 0, 0, 0, loc)
	endDate := cycle.EndDate.In(loc)
	endDate = time.Date(endDate.Year(), endDate.Month(), endDate.Day(), 0, 0, 0, 0, loc)

	nowLocal := now.In(loc)
	today := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)

	totalDays := calendarDaysBetween(startDate, endDate)
	if totalDays < 1 {
		totalDays = 1
	}
	daysElapsed := calendarDaysBetween(startDate, today) + 1
	if daysElapsed < 1 {
		daysElapsed = 1
	} else if daysElapsed > totalDays {
		daysElapsed = totalDays
	}
	daysRemaining := totalDays - daysElapsed
	if daysRemaining < 0 {
		daysRemaining = 0
	}

	var currentBalance int64
	for _, acc := range accounts {
		currentBalance += acc.Balance
	}

	var scheduledPayables int64
	for _, inv := range unpaidPayables {
		if inv.Direction != "payable" || (inv.Status != "" && inv.Status != "unpaid") {
			continue
		}
		due, err := time.ParseInLocation("2006-01-02", inv.DueDate, loc)
		if err == nil && due.Before(endDate) {
			scheduledPayables += inv.Amount
		}
	}

	var dailyBurnRate int64
	if periodExpense > 0 {
		dailyBurnRate = (periodExpense + int64(daysElapsed)/2) / int64(daysElapsed)
		if dailyBurnRate < 1 {
			dailyBurnRate = 1
		}
	}

	projectedRemainingExpense := dailyBurnRate * int64(daysRemaining)
	projectedEndBalance := currentBalance - projectedRemainingExpense - scheduledPayables

	var safeDailySpend int64
	availableAfterPayables := currentBalance - scheduledPayables
	if availableAfterPayables > 0 {
		if daysRemaining > 0 {
			safeDailySpend = availableAfterPayables / int64(daysRemaining)
		} else {
			safeDailySpend = availableAfterPayables
		}
	}

	var (
		daysUntilDepletion     *int
		estimatedDepletionDate *string
	)
	if dailyBurnRate > 0 {
		if currentBalance <= 0 {
			zero := 0
			todayStr := today.Format("2006-01-02")
			daysUntilDepletion = &zero
			estimatedDepletionDate = &todayStr
		} else {
			d := int(currentBalance / dailyBurnRate)
			dateStr := today.AddDate(0, 0, min(d, 3650)).Format("2006-01-02")
			daysUntilDepletion = &d
			estimatedDepletionDate = &dateStr
		}
	}

	status := "safe"
	switch {
	case periodExpense <= 0:
		status = "no_spend"
	case currentBalance <= 0 || projectedEndBalance < 0:
		status = "deficit"
	case projectedEndBalance < dailyBurnRate*3:
		status = "tight"
	}

	startLabel := shortIndoDate(startDate)
	basisNote := fmt.Sprintf("Dihitung dari pengeluaran %d hari berjalan sejak %s dari seluruh saldo akun aktif.", daysElapsed, startLabel)
	if scheduledPayables > 0 {
		basisNote = fmt.Sprintf("Dihitung dari pengeluaran %d hari berjalan sejak %s dan menyisihkan tagihan jatuh tempo Rp%s.", daysElapsed, startLabel, formatRupiahPlain(scheduledPayables))
	}

	return &BurnRateDTO{
		Period:                    periodDTO(cycle),
		PaydayDay:                 paydayDay,
		NextPaydayDate:            endDate.Format("2006-01-02"),
		TotalDays:                 totalDays,
		DaysElapsed:               daysElapsed,
		DaysRemaining:             daysRemaining,
		CurrentBalance:            currentBalance,
		PeriodExpense:             periodExpense,
		ScheduledPayables:         scheduledPayables,
		DailyBurnRate:             dailyBurnRate,
		SafeDailySpend:            safeDailySpend,
		ProjectedRemainingExpense: projectedRemainingExpense,
		ProjectedEndBalance:       projectedEndBalance,
		DaysUntilDepletion:        daysUntilDepletion,
		EstimatedDepletionDate:    estimatedDepletionDate,
		Status:                    status,
		BasisNote:                 basisNote,
	}
}

// BurnRate computes the active cycle burn rate, safe daily spend, and projected
// cycle-end balance from live accounts, period totals, and unpaid payables.
func (s *Service) BurnRate(ctx context.Context, q *generated.Queries, userID uuid.UUID) (BurnRateDTO, error) {
	loc, paydayDay, err := s.UserPeriodPrefs(ctx, q, userID)
	if err != nil {
		return BurnRateDTO{}, err
	}

	now := s.Now()
	activeCycle := period.CurrentCycle(loc, now, paydayDay)

	var (
		totals     SummaryDTO
		accounts   []AccountDTO
		invoices   []InvoiceDTO
		invoicesOK bool
	)
	if err := s.runParallel(ctx, q,
		func(gctx context.Context) error {
			var err error
			totals, err = totalsFor(gctx, q, userID, activeCycle)
			return err
		},
		func(gctx context.Context) error {
			var err error
			accounts, err = s.ListAccounts(gctx, q, userID)
			return err
		},
		func(gctx context.Context) error {
			var err error
			invoices, err = s.ListInvoices(gctx, q, userID, ListInvoicesInput{
				Direction: "payable",
				Status:    "unpaid",
				Limit:     100,
			})
			invoicesOK = err == nil
			return nil
		},
	); err != nil {
		return BurnRateDTO{}, err
	}

	var unpaidPayables []InvoiceDTO
	if invoicesOK {
		unpaidPayables = invoices
	}
	if br := buildBurnRate(activeCycle, paydayDay, accounts, totals.Expense, unpaidPayables, now, loc); br != nil {
		return *br, nil
	}
	return BurnRateDTO{}, nil
}
