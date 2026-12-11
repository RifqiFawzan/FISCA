package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

// PeriodDTO describes the resolved reporting window.
type PeriodDTO struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Start string `json:"start"`
	End   string `json:"end"`
}

// MonthlyTotalDTO is one point of the income/expense trend.
type MonthlyTotalDTO struct {
	Month   string `json:"month"`
	Income  int64  `json:"income"`
	Expense int64  `json:"expense"`
}

// DashboardDTO is the single round-trip payload for Home.
type DashboardDTO struct {
	Period             PeriodDTO              `json:"period"`
	Summary            SummaryDTO             `json:"summary"`
	Accounts           []AccountDTO           `json:"accounts"`
	RecentTransactions []TransactionDTO       `json:"recentTransactions"`
	TopCategories      []CategorySpendDTO     `json:"topCategories"`
	MonthlyTrend       []MonthlyTotalDTO      `json:"monthlyTrend"`
	Budget             *BudgetDTO             `json:"budget"`
	WeeklySpendingPlan *WeeklySpendingPlanDTO `json:"weeklySpendingPlan,omitempty"`
	BurnRate           *BurnRateDTO           `json:"burnRate,omitempty"`
}

// FinancialSummaryDTO is the reports header payload.
type FinancialSummaryDTO struct {
	Period       PeriodDTO          `json:"period"`
	Summary      SummaryDTO         `json:"summary"`
	Previous     SummaryDTO         `json:"previous"`
	Delta        SummaryDTO         `json:"delta"`
	Categories   []CategorySpendDTO `json:"categories"`
	MonthlyTrend []MonthlyTotalDTO  `json:"monthlyTrend"`
	BurnRate     *BurnRateDTO       `json:"burnRate,omitempty"`
}

// LargestTransactionsDTO lists the biggest expenses (or a chosen type).
type LargestTransactionsDTO struct {
	Period PeriodDTO        `json:"period"`
	Items  []TransactionDTO `json:"items"`
}

// UnusualFinding is one category flagged as unusual.
type UnusualFinding struct {
	CategoryID     *string `json:"categoryId"`
	CategoryName   string  `json:"categoryName"`
	CurrentAmount  int64   `json:"currentAmount"`
	BaselineMedian int64   `json:"baselineMedian"`
	Deviation      float64 `json:"deviation"`
	Message        string  `json:"message"`
}

// UnusualSpendingDTO always states whether the data is sufficient.
type UnusualSpendingDTO struct {
	Period         PeriodDTO        `json:"period"`
	SufficientData bool             `json:"sufficientData"`
	Method         string           `json:"method"`
	MonthsAnalyzed int              `json:"monthsAnalyzed"`
	Findings       []UnusualFinding `json:"findings"`
	Limitations    []string         `json:"limitations"`
}

// CategoryDeltaDTO is one row of the period comparison.
type CategoryDeltaDTO struct {
	CategoryID *string `json:"categoryId"`
	Name       string  `json:"name"`
	Current    int64   `json:"current"`
	Previous   int64   `json:"previous"`
	Delta      int64   `json:"delta"`
	Percent    float64 `json:"percent"`
}

// SpendingComparisonDTO compares the selected period with the one before it.
type SpendingComparisonDTO struct {
	Period     PeriodDTO          `json:"period"`
	Previous   PeriodDTO          `json:"previousPeriod"`
	Current    SummaryDTO         `json:"current"`
	Prior      SummaryDTO         `json:"previous"`
	Delta      SummaryDTO         `json:"delta"`
	Categories []CategoryDeltaDTO `json:"categories"`
}

// CashFlowPointDTO is one bucket of the cash-flow chart.
type CashFlowPointDTO struct {
	BucketStart string `json:"bucketStart"`
	Income      int64  `json:"income"`
	Expense     int64  `json:"expense"`
	Net         int64  `json:"net"`
}

// CashFlowDTO is the chart payload.
type CashFlowDTO struct {
	Period PeriodDTO          `json:"period"`
	Bucket string             `json:"bucket"`
	Points []CashFlowPointDTO `json:"points"`
}

// CashFlowForecastDTO estimates next month's cash flow from historical
// monthly averages and unpaid invoices due in that month.
type CashFlowForecastDTO struct {
	Period               PeriodDTO `json:"period"`
	SufficientData       bool      `json:"sufficientData"`
	MonthsAnalyzed       int       `json:"monthsAnalyzed"`
	BaselineIncome       int64     `json:"baselineIncome"`
	BaselineExpense      int64     `json:"baselineExpense"`
	BaselineNet          int64     `json:"baselineNet"`
	ScheduledReceivables int64     `json:"scheduledReceivables"`
	ScheduledPayables    int64     `json:"scheduledPayables"`
	OverdueReceivables   int64     `json:"overdueReceivables"`
	OverduePayables      int64     `json:"overduePayables"`
	EstimatedIncome      int64     `json:"estimatedIncome"`
	EstimatedExpense     int64     `json:"estimatedExpense"`
	EstimatedNet         int64     `json:"estimatedNet"`
	Assumptions          []string  `json:"assumptions"`
	Limitations          []string  `json:"limitations"`
}

// Dashboard builds everything the Home screen needs in one request.
func (s *Service) Dashboard(ctx context.Context, q *generated.Queries, userID uuid.UUID, periodRaw string) (DashboardDTO, error) {
	r, loc, paydayDay, err := s.resolvePeriodPrefs(ctx, q, userID, periodRaw)
	if err != nil {
		return DashboardDTO{}, err
	}

	var (
		totals     generated.GetPeriodTotalsRow
		accounts   []AccountDTO
		recentDTO  []TransactionDTO
		categories []CategorySpendDTO
		trend      []MonthlyTotalDTO
		budget     *BudgetDTO
		invoices   []InvoiceDTO
		invoicesOK bool
	)
	now := s.Now()
	activeCycle := period.CurrentCycle(loc, now, paydayDay)
	currentCycle := r.StartDate.Equal(activeCycle.StartDate) && r.EndDate.Equal(activeCycle.EndDate)

	if err := s.runParallel(ctx, q,
		func(gctx context.Context) error {
			var err error
			totals, err = q.GetPeriodTotals(gctx, generated.GetPeriodTotalsParams{
				UserID: pgUUIDValue(userID),
				FromTs: timeStampValue(r.Start),
				ToTs:   timeStampValue(r.End),
			})
			return mapDBError(err)
		},
		func(gctx context.Context) error {
			var err error
			accounts, err = s.ListAccounts(gctx, q, userID)
			return err
		},
		func(gctx context.Context) error {
			recent, err := q.GetRecentTransactions(gctx, generated.GetRecentTransactionsParams{
				UserID: pgUUIDValue(userID),
				Limit:  5,
			})
			if err != nil {
				return mapDBError(err)
			}
			cache := newTxNameCache(gctx, q, pgUUIDValue(userID))
			out := make([]TransactionDTO, 0, len(recent))
			for _, row := range recent {
				out = append(out, transactionDTO(row, cache))
			}
			recentDTO = out
			return nil
		},
		func(gctx context.Context) error {
			var err error
			categories, err = s.categoryBreakdown(gctx, q, userID, r)
			return err
		},
		func(gctx context.Context) error {
			var err error
			trend, err = s.monthlyTrend(gctx, q, userID, period.Shift(r, -5, loc), r)
			return err
		},
		func(gctx context.Context) error {
			var err error
			budget, err = s.budgetForPeriod(gctx, q, userID, r)
			return err
		},
		func(gctx context.Context) error {
			if !currentCycle {
				return nil
			}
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
		return DashboardDTO{}, err
	}

	if len(categories) > 6 {
		categories = categories[:6]
	}

	var (
		weeklyPlan *WeeklySpendingPlanDTO
		burnRate   *BurnRateDTO
	)
	if currentCycle {
		var unpaidPayables []InvoiceDTO
		if invoicesOK {
			unpaidPayables = invoices
			weeklyPlan = buildWeeklySpendingPlan(budget, unpaidPayables, r, now, loc)
		}
		burnRate = buildBurnRate(r, paydayDay, accounts, totals.Expense, unpaidPayables, now, loc)
	}

	return DashboardDTO{
		Period:             periodDTO(r),
		Summary:            SummaryDTO{Income: totals.Income, Expense: totals.Expense, Net: totals.Net},
		Accounts:           accounts,
		RecentTransactions: recentDTO,
		TopCategories:      categories,
		MonthlyTrend:       trend,
		Budget:             budget,
		WeeklySpendingPlan: weeklyPlan,
		BurnRate:           burnRate,
	}, nil
}

// FinancialSummary aggregates the selected period plus the previous one.
func (s *Service) FinancialSummary(ctx context.Context, q *generated.Queries, userID uuid.UUID, periodRaw string) (FinancialSummaryDTO, error) {
	r, loc, paydayDay, err := s.resolvePeriodPrefs(ctx, q, userID, periodRaw)
	if err != nil {
		return FinancialSummaryDTO{}, err
	}
	prev := previousPeriod(r, loc, paydayDay)
	now := s.Now()
	activeCycle := period.CurrentCycle(loc, now, paydayDay)
	currentCycle := r.StartDate.Equal(activeCycle.StartDate) && r.EndDate.Equal(activeCycle.EndDate)

	var (
		currentTotals SummaryDTO
		prevTotals    SummaryDTO
		categories    []CategorySpendDTO
		trend         []MonthlyTotalDTO
		accounts      []AccountDTO
		invoices      []InvoiceDTO
		invoicesOK    bool
	)
	if err := s.runParallel(ctx, q,
		func(gctx context.Context) error {
			var err error
			currentTotals, err = totalsFor(gctx, q, userID, r)
			return err
		},
		func(gctx context.Context) error {
			var err error
			prevTotals, err = totalsFor(gctx, q, userID, prev)
			return err
		},
		func(gctx context.Context) error {
			var err error
			categories, err = s.categoryBreakdown(gctx, q, userID, r)
			return err
		},
		func(gctx context.Context) error {
			var err error
			trend, err = s.monthlyTrend(gctx, q, userID, period.Shift(r, -5, loc), r)
			return err
		},
		func(gctx context.Context) error {
			if !currentCycle {
				return nil
			}
			var err error
			accounts, err = s.ListAccounts(gctx, q, userID)
			return err
		},
		func(gctx context.Context) error {
			if !currentCycle {
				return nil
			}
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
		return FinancialSummaryDTO{}, err
	}

	var burnRate *BurnRateDTO
	if currentCycle {
		var unpaidPayables []InvoiceDTO
		if invoicesOK {
			unpaidPayables = invoices
		}
		burnRate = buildBurnRate(r, paydayDay, accounts, currentTotals.Expense, unpaidPayables, now, loc)
	}

	return FinancialSummaryDTO{
		Period:   periodDTO(r),
		Summary:  currentTotals,
		Previous: prevTotals,
		Delta: SummaryDTO{
			Income:  currentTotals.Income - prevTotals.Income,
			Expense: currentTotals.Expense - prevTotals.Expense,
			Net:     currentTotals.Net - prevTotals.Net,
		},
		Categories:   categories,
		MonthlyTrend: trend,
		BurnRate:     burnRate,
	}, nil
}

// LargestTransactions returns the biggest transactions in the period.
func (s *Service) LargestTransactions(ctx context.Context, q *generated.Queries, userID uuid.UUID, periodRaw, txType, categoryID string, limit int) (LargestTransactionsDTO, error) {
	r, err := s.resolvePeriod(ctx, q, userID, periodRaw)
	if err != nil {
		return LargestTransactionsDTO{}, err
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	params := generated.GetLargestTransactionsParams{
		UserID:   pgUUIDValue(userID),
		FromTs:   timeStampValue(r.Start),
		ToTs:     timeStampValue(r.End),
		PageSize: int32(limit),
	}
	if t := strings.TrimSpace(txType); t != "" {
		if t != "income" && t != "expense" && t != "transfer" {
			return LargestTransactionsDTO{}, Invalid("type", "Tipe transaksi tidak valid")
		}
		params.Type = &t
	}
	if categoryID != "" {
		id, err := parseUUID(categoryID)
		if err != nil {
			return LargestTransactionsDTO{}, err
		}
		params.CategoryID = pgUUIDValue(id)
	}
	rows, err := q.GetLargestTransactions(ctx, params)
	if err != nil {
		return LargestTransactionsDTO{}, mapDBError(err)
	}
	cache := newTxNameCache(ctx, q, pgUUIDValue(userID))
	items := make([]TransactionDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, transactionDTO(row, cache))
	}
	return LargestTransactionsDTO{Period: periodDTO(r), Items: items}, nil
}

// UnusualSpending flags categories whose current spend is far above their
// median monthly spend. It reports insufficient data instead of guessing.
func (s *Service) UnusualSpending(ctx context.Context, q *generated.Queries, userID uuid.UUID, periodRaw, categoryID string) (UnusualSpendingDTO, error) {
	r, loc, err := s.resolvePeriodAndLoc(ctx, q, userID, periodRaw)
	if err != nil {
		return UnusualSpendingDTO{}, err
	}
	historyStart := period.Shift(r, -6, loc)

	params := generated.GetMonthlyCategoryTotalsParams{
		UserID: pgUUIDValue(userID),
		FromTs: timeStampValue(historyStart.Start),
		ToTs:   timeStampValue(r.End),
	}
	if categoryID != "" {
		id, err := parseUUID(categoryID)
		if err != nil {
			return UnusualSpendingDTO{}, err
		}
		params.CategoryID = pgUUIDValue(id)
	}
	rows, err := q.GetMonthlyCategoryTotals(ctx, params)
	if err != nil {
		return UnusualSpendingDTO{}, mapDBError(err)
	}

	currentKey := r.StartDate.Format("2006-01")
	type agg struct {
		name    string
		current int64
		prior   map[string]int64
	}
	byCategory := map[string]*agg{}
	months := map[string]struct{}{}
	for _, row := range rows {
		key := uuidString(row.CategoryID)
		monthKey := row.Month.Time.Format("2006-01")
		months[monthKey] = struct{}{}
		entry, ok := byCategory[key]
		if !ok {
			entry = &agg{name: row.CategoryName, prior: map[string]int64{}}
			byCategory[key] = entry
		}
		if monthKey == currentKey {
			entry.current = row.Total
		} else {
			entry.prior[monthKey] = row.Total
		}
	}

	findings := make([]UnusualFinding, 0)
	for key, entry := range byCategory {
		if entry.current <= 0 || len(entry.prior) < 3 {
			continue
		}
		baseline := make([]int64, 0, len(entry.prior))
		for _, total := range entry.prior {
			baseline = append(baseline, total)
		}
		median := medianInt64(baseline)
		if median <= 0 {
			continue
		}
		deviation := medianAbsoluteDeviation(baseline, median)
		scale := 1.4826 * deviation
		if scale == 0 {
			scale = float64(median) * 0.2
		}
		threshold := float64(median) + 3*scale
		if float64(entry.current) <= threshold {
			continue
		}
		var catPtr *string
		if key != "" {
			v := key
			catPtr = &v
		}
		findings = append(findings, UnusualFinding{
			CategoryID:     catPtr,
			CategoryName:   entry.name,
			CurrentAmount:  entry.current,
			BaselineMedian: median,
			Deviation:      float64(entry.current-median) / float64(median),
			Message:        "Pengeluaran " + entry.name + " jauh di atas kebiasaan bulananmu.",
		})
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].CurrentAmount > findings[j].CurrentAmount })
	if findings == nil {
		findings = []UnusualFinding{}
	}

	sufficient := len(months) >= 4
	limitations := []string{}
	if !sufficient {
		limitations = append(limitations, "Butuh minimal 4 bulan data pengeluaran untuk mendeteksi pola.")
	}

	return UnusualSpendingDTO{
		Period:         periodDTO(r),
		SufficientData: sufficient,
		Method:         "median_mad",
		MonthsAnalyzed: len(months),
		Findings:       findings,
		Limitations:    limitations,
	}, nil
}

// SpendingComparison compares the period with the previous period.
func (s *Service) SpendingComparison(ctx context.Context, q *generated.Queries, userID uuid.UUID, periodRaw string) (SpendingComparisonDTO, error) {
	r, loc, paydayDay, err := s.resolvePeriodPrefs(ctx, q, userID, periodRaw)
	if err != nil {
		return SpendingComparisonDTO{}, err
	}
	prev := previousPeriod(r, loc, paydayDay)

	var (
		currentTotals SummaryDTO
		prevTotals    SummaryDTO
		currentCats   []generated.GetSpendingByCategoryRow
		prevCats      []generated.GetSpendingByCategoryRow
	)
	if err := s.runParallel(ctx, q,
		func(gctx context.Context) error {
			var err error
			currentTotals, err = totalsFor(gctx, q, userID, r)
			return err
		},
		func(gctx context.Context) error {
			var err error
			prevTotals, err = totalsFor(gctx, q, userID, prev)
			return err
		},
		func(gctx context.Context) error {
			var err error
			currentCats, err = q.GetSpendingByCategory(gctx, generated.GetSpendingByCategoryParams{
				UserID: pgUUIDValue(userID), FromTs: timeStampValue(r.Start), ToTs: timeStampValue(r.End),
			})
			return mapDBError(err)
		},
		func(gctx context.Context) error {
			var err error
			prevCats, err = q.GetSpendingByCategory(gctx, generated.GetSpendingByCategoryParams{
				UserID: pgUUIDValue(userID), FromTs: timeStampValue(prev.Start), ToTs: timeStampValue(prev.End),
			})
			return mapDBError(err)
		},
	); err != nil {
		return SpendingComparisonDTO{}, err
	}

	type pair struct {
		name     string
		current  int64
		previous int64
	}
	merged := map[string]*pair{}
	for _, row := range prevCats {
		key := uuidString(row.CategoryID)
		merged[key] = &pair{name: row.CategoryName, previous: row.Total}
	}
	for _, row := range currentCats {
		key := uuidString(row.CategoryID)
		entry, ok := merged[key]
		if !ok {
			entry = &pair{name: row.CategoryName}
			merged[key] = entry
		}
		entry.current = row.Total
	}
	categories := make([]CategoryDeltaDTO, 0, len(merged))
	for key, entry := range merged {
		var catPtr *string
		if key != "" {
			v := key
			catPtr = &v
		}
		percent := 0.0
		if entry.previous > 0 {
			percent = float64(entry.current-entry.previous) / float64(entry.previous)
		}
		categories = append(categories, CategoryDeltaDTO{
			CategoryID: catPtr,
			Name:       entry.name,
			Current:    entry.current,
			Previous:   entry.previous,
			Delta:      entry.current - entry.previous,
			Percent:    percent,
		})
	}
	sort.Slice(categories, func(i, j int) bool { return categories[i].Current > categories[j].Current })

	return SpendingComparisonDTO{
		Period:   periodDTO(r),
		Previous: periodDTO(prev),
		Current:  currentTotals,
		Prior:    prevTotals,
		Delta: SummaryDTO{
			Income:  currentTotals.Income - prevTotals.Income,
			Expense: currentTotals.Expense - prevTotals.Expense,
			Net:     currentTotals.Net - prevTotals.Net,
		},
		Categories: categories,
	}, nil
}

// CashFlow returns income/expense buckets.
func (s *Service) CashFlow(ctx context.Context, q *generated.Queries, userID uuid.UUID, periodRaw, bucket string) (CashFlowDTO, error) {
	r, err := s.resolvePeriod(ctx, q, userID, periodRaw)
	if err != nil {
		return CashFlowDTO{}, err
	}
	bucket = strings.TrimSpace(bucket)
	if bucket == "" {
		bucket = "day"
	}
	switch bucket {
	case "day", "week", "month":
	default:
		return CashFlowDTO{}, Invalid("bucket", "Bucket harus day, week, atau month")
	}
	rows, err := q.GetCashFlowBuckets(ctx, generated.GetCashFlowBucketsParams{
		Bucket: bucket,
		UserID: pgUUIDValue(userID),
		FromTs: timeStampValue(r.Start),
		ToTs:   timeStampValue(r.End),
	})
	if err != nil {
		return CashFlowDTO{}, mapDBError(err)
	}
	points := make([]CashFlowPointDTO, 0, len(rows))
	for _, row := range rows {
		points = append(points, CashFlowPointDTO{
			BucketStart: timestamp(row.BucketStart).Format(time.RFC3339),
			Income:      row.Income,
			Expense:     row.Expense,
			Net:         row.Income - row.Expense,
		})
	}
	return CashFlowDTO{Period: periodDTO(r), Bucket: bucket, Points: points}, nil
}

// CashFlowForecast estimates next month's cash flow from up to three completed
// historical months plus unpaid invoices due in that month.
func (s *Service) CashFlowForecast(ctx context.Context, q *generated.Queries, userID uuid.UUID) (CashFlowForecastDTO, error) {
	loc, paydayDay := s.periodPrefs(ctx, q, userID)
	now := s.Now()
	nowLocal := now.In(loc)
	curr := period.CurrentCycle(loc, now, paydayDay)
	next := period.ShiftCycle(curr, 1, loc, paydayDay)
	histStart := period.ShiftCycle(curr, -3, loc, paydayDay)

	var (
		rows    []generated.GetMonthlyTotalsRow
		dueNext generated.SumUnpaidInvoicesDueBetweenRow
		overdue generated.SumUnpaidInvoicesOverdueRow
	)
	if err := s.runParallel(ctx, q,
		func(gctx context.Context) error {
			var err error
			rows, err = q.GetMonthlyTotals(gctx, generated.GetMonthlyTotalsParams{
				UserID: pgUUIDValue(userID),
				FromTs: timeStampValue(histStart.Start),
				ToTs:   timeStampValue(curr.Start),
			})
			return mapDBError(err)
		},
		func(gctx context.Context) error {
			var err error
			dueNext, err = q.SumUnpaidInvoicesDueBetween(gctx, generated.SumUnpaidInvoicesDueBetweenParams{
				UserID:   pgUUIDValue(userID),
				FromDate: dateValue(next.StartDate),
				ToDate:   dateValue(next.EndDate),
			})
			return mapDBError(err)
		},
		func(gctx context.Context) error {
			var err error
			overdue, err = q.SumUnpaidInvoicesOverdue(gctx, generated.SumUnpaidInvoicesOverdueParams{
				UserID:     pgUUIDValue(userID),
				BeforeDate: dateValue(nowLocal),
			})
			return mapDBError(err)
		},
	); err != nil {
		return CashFlowForecastDTO{}, err
	}

	var monthsAnalyzed int
	var baselineIncome, baselineExpense int64
	usedCurrentPartial := false

	if len(rows) > 0 {
		monthsAnalyzed = len(rows)
		var sumIn, sumOut int64
		for _, row := range rows {
			sumIn += row.Income
			sumOut += row.Expense
		}
		baselineIncome = sumIn / int64(monthsAnalyzed)
		baselineExpense = sumOut / int64(monthsAnalyzed)
	} else {
		currTotals, err := totalsFor(ctx, q, userID, curr)
		if err != nil {
			return CashFlowForecastDTO{}, err
		}
		if currTotals.Income > 0 || currTotals.Expense > 0 {
			monthsAnalyzed = 1
			baselineIncome = currTotals.Income
			baselineExpense = currTotals.Expense
			usedCurrentPartial = true
		}
	}
	baselineNet := baselineIncome - baselineExpense

	estimatedIncome := baselineIncome + dueNext.ReceivableTotal
	estimatedExpense := baselineExpense + dueNext.PayableTotal
	estimatedNet := estimatedIncome - estimatedExpense
	sufficient := monthsAnalyzed >= 2 && !usedCurrentPartial

	assumptions := []string{}
	limitations := []string{}
	if usedCurrentPartial {
		assumptions = append(assumptions, "Basis historis memakai transaksi bulan berjalan karena belum ada bulan penuh sebelumnya.")
	} else if monthsAnalyzed > 0 {
		assumptions = append(assumptions, fmt.Sprintf("Basis historis diambil dari rata-rata %d bulan selesai terakhir.", monthsAnalyzed))
	}
	assumptions = append(assumptions, "Invoice belum dibayar yang jatuh tempo pada bulan target ditambahkan ke sisi pemasukan atau pengeluaran.")

	if monthsAnalyzed == 0 {
		limitations = append(limitations, "Belum ada riwayat transaksi historis; estimasi hanya bersumber dari invoice jatuh tempo bulan depan.")
	} else if monthsAnalyzed < 2 || usedCurrentPartial {
		limitations = append(limitations, "Butuh minimal 2 bulan kalender penuh riwayat transaksi agar proyeksi lebih stabil.")
	}
	if dueNext.PayableTotal > 0 || dueNext.ReceivableTotal > 0 {
		limitations = append(limitations, "Jika invoice bulan depan termasuk pengeluaran rutin yang sudah tercermin di rata-rata historis, nilainya berpotensi terhitung ganda.")
	}
	if overdue.PayableTotal > 0 || overdue.ReceivableTotal > 0 {
		limitations = append(limitations, "Terdapat invoice lewat jatuh tempo yang belum masuk hitungan bulan target.")
	}
	limitations = append(limitations, "FISCA belum memodelkan jadwal gaji atau langganan otomatis secara terpisah.")

	return CashFlowForecastDTO{
		Period:               periodDTO(next),
		SufficientData:       sufficient,
		MonthsAnalyzed:       monthsAnalyzed,
		BaselineIncome:       baselineIncome,
		BaselineExpense:      baselineExpense,
		BaselineNet:          baselineNet,
		ScheduledReceivables: dueNext.ReceivableTotal,
		ScheduledPayables:    dueNext.PayableTotal,
		OverdueReceivables:   overdue.ReceivableTotal,
		OverduePayables:      overdue.PayableTotal,
		EstimatedIncome:      estimatedIncome,
		EstimatedExpense:     estimatedExpense,
		EstimatedNet:         estimatedNet,
		Assumptions:          assumptions,
		Limitations:          limitations,
	}, nil
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func (s *Service) resolvePeriod(ctx context.Context, q *generated.Queries, userID uuid.UUID, raw string) (period.Range, error) {
	r, _, err := s.resolvePeriodAndLoc(ctx, q, userID, raw)
	return r, err
}

func (s *Service) resolvePeriodAndLoc(ctx context.Context, q *generated.Queries, userID uuid.UUID, raw string) (period.Range, *time.Location, error) {
	r, loc, _, err := s.resolvePeriodPrefs(ctx, q, userID, raw)
	return r, loc, err
}

func (s *Service) resolvePeriodPrefs(ctx context.Context, q *generated.Queries, userID uuid.UUID, raw string) (period.Range, *time.Location, int, error) {
	loc, paydayDay, err := s.UserPeriodPrefs(ctx, q, userID)
	if err != nil {
		return period.Range{}, nil, 1, err
	}
	r, err := period.ParseWithPayday(raw, loc, s.Now(), paydayDay)
	if err != nil {
		return period.Range{}, nil, 1, Invalid("period", err.Error())
	}
	return r, loc, paydayDay, nil
}

func previousPeriod(r period.Range, loc *time.Location, paydayDay int) period.Range {
	if paydayDay > 1 && r.StartDate.In(loc).Day() == paydayDay && r.EndDate.In(loc).Day() == paydayDay {
		return period.ShiftCycle(r, -1, loc, paydayDay)
	}
	return period.Shift(r, -1, loc)
}

// periodSummary returns just income/expense/net for a period without loading
// accounts, recent rows, trends, or budgets.
func (s *Service) periodSummary(ctx context.Context, q *generated.Queries, userID uuid.UUID, raw string) (PeriodDTO, SummaryDTO, error) {
	r, err := s.resolvePeriod(ctx, q, userID, raw)
	if err != nil {
		return PeriodDTO{}, SummaryDTO{}, err
	}
	sum, err := totalsFor(ctx, q, userID, r)
	if err != nil {
		return PeriodDTO{}, SummaryDTO{}, err
	}
	return periodDTO(r), sum, nil
}

func totalsFor(ctx context.Context, q *generated.Queries, userID uuid.UUID, r period.Range) (SummaryDTO, error) {
	row, err := q.GetPeriodTotals(ctx, generated.GetPeriodTotalsParams{
		UserID: pgUUIDValue(userID),
		FromTs: timeStampValue(r.Start),
		ToTs:   timeStampValue(r.End),
	})
	if err != nil {
		return SummaryDTO{}, mapDBError(err)
	}
	return SummaryDTO{Income: row.Income, Expense: row.Expense, Net: row.Net}, nil
}

func (s *Service) categoryBreakdown(ctx context.Context, q *generated.Queries, userID uuid.UUID, r period.Range) ([]CategorySpendDTO, error) {
	rows, err := q.GetSpendingByCategory(ctx, generated.GetSpendingByCategoryParams{
		UserID: pgUUIDValue(userID),
		FromTs: timeStampValue(r.Start),
		ToTs:   timeStampValue(r.End),
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	var total int64
	for _, row := range rows {
		total += row.Total
	}
	out := make([]CategorySpendDTO, 0, len(rows))
	for _, row := range rows {
		percent := 0.0
		if total > 0 {
			percent = float64(row.Total) / float64(total)
		}
		out = append(out, CategorySpendDTO{
			CategoryID:       uuidPtr(row.CategoryID),
			Name:             row.CategoryName,
			Color:            row.Color,
			Total:            row.Total,
			TransactionCount: row.TransactionCount,
			Percent:          percent,
		})
	}
	return out, nil
}

func (s *Service) monthlyTrend(ctx context.Context, q *generated.Queries, userID uuid.UUID, start, end period.Range) ([]MonthlyTotalDTO, error) {
	rows, err := q.GetMonthlyTotals(ctx, generated.GetMonthlyTotalsParams{
		UserID: pgUUIDValue(userID),
		FromTs: timeStampValue(start.Start),
		ToTs:   timeStampValue(end.End),
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	out := make([]MonthlyTotalDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, MonthlyTotalDTO{
			Month:   row.Month.Time.Format("2006-01"),
			Income:  row.Income,
			Expense: row.Expense,
		})
	}
	return out, nil
}

func periodDTO(r period.Range) PeriodDTO {
	return PeriodDTO{
		Key:   r.Key,
		Label: r.Label,
		Start: r.Start.Format(time.RFC3339),
		End:   r.End.Format(time.RFC3339),
	}
}

func medianInt64(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func medianAbsoluteDeviation(values []int64, median int64) float64 {
	if len(values) == 0 {
		return 0
	}
	deviations := make([]int64, 0, len(values))
	for _, v := range values {
		d := v - median
		if d < 0 {
			d = -d
		}
		deviations = append(deviations, d)
	}
	return float64(medianInt64(deviations))
}

// periodPrefs resolves the user's timezone and payday cycle day, defaulting to Asia/Jakarta and day 1.
func (s *Service) periodPrefs(ctx context.Context, q *generated.Queries, userID uuid.UUID) (*time.Location, int) {
	loc, paydayDay, err := s.UserPeriodPrefs(ctx, q, userID)
	if err != nil {
		return period.Location("Asia/Jakarta"), 1
	}
	return loc, paydayDay
}

// location resolves the user's timezone for period calculations.
func (s *Service) location(ctx context.Context, q *generated.Queries, userID uuid.UUID) *time.Location {
	loc, _ := s.periodPrefs(ctx, q, userID)
	return loc
}
