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

const (
	emergencyFundTargetMonths = 6
	healthyDebtRatioThreshold = 0.30
	targetSavingsRate         = 0.20
	healthCompletedLookback   = 3
)

// EmergencyFundMetricDTO measures how many months of expenses current active
// account balances can sustain relative to a 6-month benchmark.
type EmergencyFundMetricDTO struct {
	LiquidBalance         int64    `json:"liquidBalance"`
	AverageMonthlyExpense int64    `json:"averageMonthlyExpense"`
	RunwayMonths          *float64 `json:"runwayMonths"`
	TargetMonths          int      `json:"targetMonths"`
	RecommendedFund       int64    `json:"recommendedFund"`
	Shortfall             int64    `json:"shortfall"`
	ExpenseBasis          string   `json:"expenseBasis"`
	CyclesAnalyzed        int      `json:"cyclesAnalyzed"`
	Status                string   `json:"status"`
}

// DebtRatioMetricDTO compares unpaid payable obligations from Invoices against
// average monthly income.
type DebtRatioMetricDTO struct {
	TotalUnpaidPayables  int64    `json:"totalUnpaidPayables"`
	CurrentCyclePayables int64    `json:"currentCyclePayables"`
	OverduePayables      int64    `json:"overduePayables"`
	UnpaidPayableCount   int      `json:"unpaidPayableCount"`
	OverduePayableCount  int      `json:"overduePayableCount"`
	AverageMonthlyIncome int64    `json:"averageMonthlyIncome"`
	DebtToIncomeRatio    *float64 `json:"debtToIncomeRatio"`
	HealthyThreshold     float64  `json:"healthyThreshold"`
	IncomeBasis          string   `json:"incomeBasis"`
	CyclesAnalyzed       int      `json:"cyclesAnalyzed"`
	Status               string   `json:"status"`
}

// SavingsRateMetricDTO summarizes net cash retention during the active cycle.
type SavingsRateMetricDTO struct {
	PeriodIncome  int64    `json:"periodIncome"`
	PeriodExpense int64    `json:"periodExpense"`
	PeriodNet     int64    `json:"periodNet"`
	Rate          *float64 `json:"rate"`
	TargetRate    float64  `json:"targetRate"`
	Status        string   `json:"status"`
}

// FinancialHealthDTO aggregates runway, debt-to-income, and savings rate for
// the user's current payday cycle along with explicit assumptions and caveats.
type FinancialHealthDTO struct {
	Period          PeriodDTO              `json:"period"`
	PaydayDay       int                    `json:"paydayDay"`
	OverallStatus   string                 `json:"overallStatus"`
	SufficientData  bool                   `json:"sufficientData"`
	CompletedCycles int                    `json:"completedCycles"`
	EmergencyFund   EmergencyFundMetricDTO `json:"emergencyFund"`
	DebtRatio       DebtRatioMetricDTO     `json:"debtRatio"`
	SavingsRate     SavingsRateMetricDTO   `json:"savingsRate"`
	Assumptions     []string               `json:"assumptions"`
	Limitations     []string               `json:"limitations"`
}

// FinancialHealth computes deterministic financial health metrics from live
// ledger balances, completed payday cycles, and unpaid payable invoices.
func (s *Service) FinancialHealth(ctx context.Context, q *generated.Queries, userID uuid.UUID) (FinancialHealthDTO, error) {
	loc, paydayDay, err := s.UserPeriodPrefs(ctx, q, userID)
	if err != nil {
		return FinancialHealthDTO{}, err
	}

	now := s.Now()
	activeCycle := period.CurrentCycle(loc, now, paydayDay)
	var prevCycles [healthCompletedLookback]period.Range
	for i := range prevCycles {
		prevCycles[i] = period.ShiftCycle(activeCycle, -(i + 1), loc, paydayDay)
	}

	var (
		accounts      []AccountDTO
		unpaidRows    []generated.Invoice
		currentTotals SummaryDTO
		prevTotals    [healthCompletedLookback]SummaryDTO
	)

	if err := s.runParallel(ctx, q,
		func(gctx context.Context) error {
			var err error
			accounts, err = s.ListAccounts(gctx, q, userID)
			return err
		},
		func(gctx context.Context) error {
			var err error
			unpaidRows, err = q.ListUnpaidInvoicesByUser(gctx, pgUUIDValue(userID))
			return mapDBError(err)
		},
		func(gctx context.Context) error {
			var err error
			currentTotals, err = totalsFor(gctx, q, userID, activeCycle)
			return err
		},
		func(gctx context.Context) error {
			var err error
			prevTotals[0], err = totalsFor(gctx, q, userID, prevCycles[0])
			return err
		},
		func(gctx context.Context) error {
			var err error
			prevTotals[1], err = totalsFor(gctx, q, userID, prevCycles[1])
			return err
		},
		func(gctx context.Context) error {
			var err error
			prevTotals[2], err = totalsFor(gctx, q, userID, prevCycles[2])
			return err
		},
	); err != nil {
		return FinancialHealthDTO{}, err
	}

	nowLocal := now.In(loc)
	unpaidInvoices := make([]InvoiceDTO, 0, len(unpaidRows))
	for _, row := range unpaidRows {
		unpaidInvoices = append(unpaidInvoices, invoiceDTO(row, nowLocal, nil))
	}

	return buildFinancialHealth(activeCycle, paydayDay, accounts, currentTotals, prevTotals[:], unpaidInvoices, now, loc), nil
}

func buildFinancialHealth(
	cycle period.Range,
	paydayDay int,
	accounts []AccountDTO,
	currentTotals SummaryDTO,
	completedTotals []SummaryDTO,
	unpaidInvoices []InvoiceDTO,
	now time.Time,
	loc *time.Location,
) FinancialHealthDTO {
	if loc == nil {
		loc = period.Location("")
	}
	paydayDay = period.NormalizePayday(paydayDay)

	startDate := midnightIn(cycle.StartDate, loc)
	endDate := midnightIn(cycle.EndDate, loc)
	today := midnightIn(now, loc)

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

	var completedCycles int
	var sumCompletedIncome, sumCompletedExpense int64
	for _, c := range completedTotals {
		// Only count cycles with recorded activity so a new user's average is not diluted by empty months.
		if c.Income > 0 || c.Expense > 0 {
			completedCycles++
			sumCompletedIncome += c.Income
			sumCompletedExpense += c.Expense
		}
	}

	var liquidBalance int64
	for _, acc := range accounts {
		liquidBalance += acc.Balance
	}

	emergencyFund := computeEmergencyFund(liquidBalance, currentTotals.Expense, sumCompletedExpense, completedCycles, totalDays, daysElapsed)
	debtRatio := computeDebtRatio(currentTotals.Income, sumCompletedIncome, completedCycles, unpaidInvoices, today, endDate, loc)
	savingsRate := computeSavingsRate(currentTotals)

	sufficientData := completedCycles >= 2 &&
		emergencyFund.ExpenseBasis == "historical_cycles" &&
		debtRatio.IncomeBasis == "historical_cycles"

	overallStatus := classifyOverallHealth(emergencyFund.Status, debtRatio.Status, savingsRate.Status)
	assumptions, limitations := buildHealthNotes(emergencyFund, debtRatio, sufficientData, completedCycles, daysElapsed, totalDays)

	return FinancialHealthDTO{
		Period:          periodDTO(cycle),
		PaydayDay:       paydayDay,
		OverallStatus:   overallStatus,
		SufficientData:  sufficientData,
		CompletedCycles: completedCycles,
		EmergencyFund:   emergencyFund,
		DebtRatio:       debtRatio,
		SavingsRate:     savingsRate,
		Assumptions:     assumptions,
		Limitations:     limitations,
	}
}

func midnightIn(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
}

func roundedAverage(sum int64, count int) int64 {
	if sum <= 0 || count <= 0 {
		return 0
	}
	avg := (sum + int64(count)/2) / int64(count)
	if avg < 1 {
		return 1
	}
	return avg
}

func computeEmergencyFund(
	liquidBalance int64,
	currentExpense int64,
	sumCompletedExpense int64,
	completedCycles int,
	totalDays int,
	daysElapsed int,
) EmergencyFundMetricDTO {
	var avgMonthlyExpense int64
	expenseBasis := "none"
	cyclesAnalyzed := 0

	if completedCycles > 0 && sumCompletedExpense > 0 {
		avgMonthlyExpense = roundedAverage(sumCompletedExpense, completedCycles)
		expenseBasis = "historical_cycles"
		cyclesAnalyzed = completedCycles
	} else if currentExpense > 0 {
		avgMonthlyExpense = (currentExpense*int64(totalDays) + int64(daysElapsed)/2) / int64(daysElapsed)
		if avgMonthlyExpense < currentExpense {
			avgMonthlyExpense = currentExpense
		}
		expenseBasis = "current_cycle_projected"
	}

	var (
		recommendedFund int64
		shortfall       int64
		runwayMonths    *float64
	)
	status := "no_data"

	if avgMonthlyExpense > 0 {
		recommendedFund = avgMonthlyExpense * int64(emergencyFundTargetMonths)
		if liquidBalance < recommendedFund {
			shortfall = recommendedFund - liquidBalance
		}

		usableLiquid := max(int64(0), liquidBalance)
		raw := float64(usableLiquid) / float64(avgMonthlyExpense)
		var rounded float64
		switch {
		case usableLiquid == 0:
			rounded = 0
		case raw < 0.1:
			rounded = math.Round(raw*100) / 100
			if rounded < 0.01 {
				rounded = 0.01
			}
		default:
			rounded = math.Round(raw*10) / 10
		}
		runwayMonths = &rounded

		switch {
		case rounded >= 6.0:
			status = "strong"
		case rounded >= 3.0:
			status = "adequate"
		case rounded >= 1.0:
			status = "low"
		default:
			status = "critical"
		}
	}

	return EmergencyFundMetricDTO{
		LiquidBalance:         liquidBalance,
		AverageMonthlyExpense: avgMonthlyExpense,
		RunwayMonths:          runwayMonths,
		TargetMonths:          emergencyFundTargetMonths,
		RecommendedFund:       recommendedFund,
		Shortfall:             shortfall,
		ExpenseBasis:          expenseBasis,
		CyclesAnalyzed:        cyclesAnalyzed,
		Status:                status,
	}
}

func computeDebtRatio(
	currentIncome int64,
	sumCompletedIncome int64,
	completedCycles int,
	unpaidInvoices []InvoiceDTO,
	today time.Time,
	cycleEnd time.Time,
	loc *time.Location,
) DebtRatioMetricDTO {
	var avgMonthlyIncome int64
	incomeBasis := "none"
	cyclesAnalyzed := 0

	if completedCycles > 0 && sumCompletedIncome > 0 {
		avgMonthlyIncome = roundedAverage(sumCompletedIncome, completedCycles)
		incomeBasis = "historical_cycles"
		cyclesAnalyzed = completedCycles
	} else if currentIncome > 0 {
		// Never extrapolate lump-sum income across remaining days in the cycle.
		avgMonthlyIncome = currentIncome
		incomeBasis = "current_cycle"
	}

	var (
		totalUnpaidPayables  int64
		currentCyclePayables int64
		overduePayables      int64
		unpaidPayableCount   int
		overduePayableCount  int
	)
	for _, inv := range unpaidInvoices {
		if inv.Direction != "payable" || (inv.Status != "" && inv.Status != "unpaid") {
			continue
		}
		totalUnpaidPayables += inv.Amount
		unpaidPayableCount++

		due, err := time.ParseInLocation(invoiceDateLayout, inv.DueDate, loc)
		if err != nil {
			continue
		}
		if due.Before(today) {
			overduePayables += inv.Amount
			overduePayableCount++
		}
		if due.Before(cycleEnd) {
			currentCyclePayables += inv.Amount
		}
	}

	var ratioPtr *float64
	status := "no_data"

	if avgMonthlyIncome <= 0 {
		if totalUnpaidPayables > 0 {
			status = "no_income"
		}
	} else {
		ratio := math.Round((float64(totalUnpaidPayables)/float64(avgMonthlyIncome))*1000) / 1000
		if totalUnpaidPayables > 0 && ratio == 0 {
			ratio = 0.001
		}
		ratioPtr = &ratio

		switch {
		case totalUnpaidPayables == 0:
			status = "debt_free"
		case ratio <= healthyDebtRatioThreshold:
			status = "healthy"
		case ratio <= 0.45:
			status = "caution"
		default:
			status = "high"
		}
	}

	return DebtRatioMetricDTO{
		TotalUnpaidPayables:  totalUnpaidPayables,
		CurrentCyclePayables: currentCyclePayables,
		OverduePayables:      overduePayables,
		UnpaidPayableCount:   unpaidPayableCount,
		OverduePayableCount:  overduePayableCount,
		AverageMonthlyIncome: avgMonthlyIncome,
		DebtToIncomeRatio:    ratioPtr,
		HealthyThreshold:     healthyDebtRatioThreshold,
		IncomeBasis:          incomeBasis,
		CyclesAnalyzed:       cyclesAnalyzed,
		Status:               status,
	}
}

func computeSavingsRate(totals SummaryDTO) SavingsRateMetricDTO {
	var ratePtr *float64
	status := "no_income"

	if totals.Income > 0 {
		rate := math.Round((float64(totals.Net)/float64(totals.Income))*1000) / 1000
		ratePtr = &rate

		switch {
		case rate < 0:
			status = "deficit"
		case rate < 0.10:
			status = "low"
		case rate < targetSavingsRate:
			status = "moderate"
		default:
			status = "healthy"
		}
	}

	return SavingsRateMetricDTO{
		PeriodIncome:  totals.Income,
		PeriodExpense: totals.Expense,
		PeriodNet:     totals.Net,
		Rate:          ratePtr,
		TargetRate:    targetSavingsRate,
		Status:        status,
	}
}

func classifyOverallHealth(runwayStatus, debtStatus, savingsStatus string) string {
	switch {
	case runwayStatus == "critical" || debtStatus == "high" || debtStatus == "no_income" || savingsStatus == "deficit":
		return "critical"
	case runwayStatus == "low" || debtStatus == "caution" || savingsStatus == "low":
		return "attention"
	case runwayStatus == "no_data" || (debtStatus == "no_data" && savingsStatus == "no_income"):
		return "insufficient_data"
	case runwayStatus == "strong" && (debtStatus == "debt_free" || debtStatus == "healthy") && savingsStatus == "healthy":
		return "strong"
	default:
		return "fair"
	}
}

func buildHealthNotes(
	ef EmergencyFundMetricDTO,
	dr DebtRatioMetricDTO,
	sufficientData bool,
	completedCycles int,
	daysElapsed int,
	totalDays int,
) ([]string, []string) {
	assumptions := []string{
		"Dana likuid dihitung dari seluruh saldo akun aktif pada ledger tanpa menghitung target tabungan secara ganda.",
	}
	switch ef.ExpenseBasis {
	case "historical_cycles":
		assumptions = append(assumptions, fmt.Sprintf("Rata-rata pengeluaran bulanan dihitung dari %d siklus selesai terakhir yang memiliki aktivitas.", ef.CyclesAnalyzed))
	case "current_cycle_projected":
		assumptions = append(assumptions, fmt.Sprintf("Rata-rata pengeluaran diproyeksikan dari %d dari %d hari siklus berjalan karena belum ada siklus selesai sebelumnya.", daysElapsed, totalDays))
	}

	switch dr.IncomeBasis {
	case "historical_cycles":
		assumptions = append(assumptions, fmt.Sprintf("Rata-rata pemasukan bulanan dihitung dari %d siklus selesai terakhir yang memiliki aktivitas.", dr.CyclesAnalyzed))
	case "current_cycle":
		assumptions = append(assumptions, "Rata-rata pemasukan memakai total pemasukan siklus berjalan tanpa ekstrapolasi harian.")
	}

	assumptions = append(assumptions, "Rasio utang membandingkan total tagihan payable yang belum lunas di Tagihan & Invoice terhadap rata-rata pemasukan bulanan (piutang klien tidak dikurangkan).")

	limitations := []string{}
	if !sufficientData {
		limitations = append(limitations, fmt.Sprintf("Baru tersedia %d siklus selesai dengan data pemasukan dan pengeluaran; butuh minimal 2 siklus penuh agar patokan lebih stabil.", completedCycles))
	}
	if ef.ExpenseBasis == "none" {
		limitations = append(limitations, "Belum ada transaksi pengeluaran untuk menghitung ketahanan dana darurat.")
	}
	if dr.IncomeBasis == "none" {
		limitations = append(limitations, "Belum ada transaksi pemasukan untuk menghitung rasio utang dan rasio tabungan.")
	}
	if dr.OverduePayableCount > 0 {
		limitations = append(limitations, fmt.Sprintf("Terdapat %d tagihan lewat jatuh tempo sebesar Rp%s yang masih belum dilunasi.", dr.OverduePayableCount, formatRupiahPlain(dr.OverduePayables)))
	}
	limitations = append(limitations,
		"Kewajiban di luar menu Tagihan & Invoice atau cicilan yang belum dicatat tidak ikut terhitung.",
		"Metrik ini bersifat informasional berdasarkan catatan Anda di FISCA, bukan nasihat keuangan profesional.",
	)

	return assumptions, limitations
}
