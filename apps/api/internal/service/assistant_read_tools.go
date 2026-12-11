package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

type toolSpendingComparison struct {
	Comparison SpendingComparisonDTO
	Largest    LargestTransactionsDTO
}

type budgetStatusToolArgs struct {
	Period string `json:"period"`
}

type unpaidInvoicesToolArgs struct {
	Direction string `json:"direction"`
}

type compareSpendingToolArgs struct {
	Period string `json:"period"`
}

type largestTxToolArgs struct {
	Period   string `json:"period"`
	Type     string `json:"type"`
	Category string `json:"category"`
	Limit    int    `json:"limit"`
}

type unusualSpendingToolArgs struct {
	Period   string `json:"period"`
	Category string `json:"category"`
}

type budgetProposalToolArgs struct {
	Period    string `json:"period"`
	Amount    int64  `json:"amount"`
	Category  string `json:"category"`
	Rationale string `json:"rationale"`
}

type toolBudgetProposalResult struct {
	Proposal     BudgetProposalDTO
	PeriodLabel  string
	CategoryName string
	Amount       int64
	Skipped      bool
}

var (
	budgetProposalVerbRe = regexp.MustCompile(`^(?:(?:di)?ubah|(?:di)?rubah|(?:di)?ganti|atur|naikkan|turunkan|buat|bikin|set|usulkan|tambah(?:kan)?|potong|kurangi)$`)
	budgetNegateTargetRe = regexp.MustCompile(`^(?:budget|anggaran|proposal|jadi|menjadi)$`)
)

func budgetProposalToolDefinition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Type: "function",
		Function: ai.ToolFunctionDef{
			Name:        "create_budget_proposal",
			Description: "Membuat proposal perubahan anggaran (budget keseluruhan atau alokasi kategori) saat user secara eksplisit meminta mengubah/mengatur budget. Perubahan baru berlaku setelah user setujui.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"period": map[string]any{
						"type":        "string",
						"description": "Periode budget opsional (default this_month): this_month, last_month, atau YYYY-MM.",
					},
					"amount": map[string]any{
						"type":        "integer",
						"description": "Nominal rupiah batas budget atau alokasi kategori (> 0).",
					},
					"category": map[string]any{
						"type":        "string",
						"description": "Nama kategori pengeluaran opsional; kosongkan untuk mengubah batas budget keseluruhan.",
					},
					"rationale": map[string]any{
						"type":        "string",
						"description": "Alasan singkat usulan perubahan.",
					},
				},
				"required": []string{"amount"},
			},
		},
	}
}

func domainReadToolDefinitions() []ai.ToolDefinition {
	return []ai.ToolDefinition{
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "get_balances",
				Description: "Mengambil daftar akun keuangan beserta saldo aktual masing-masing dan total saldo.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
					"required":   []string{},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "get_budget_status",
				Description: "Mengambil status anggaran/budget untuk satu periode (terpakai, sisa, kategori melewati batas, dan pengeluaran di luar anggaran).",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"period": map[string]any{
							"type":        "string",
							"description": "Periode opsional (default this_month): this_month, last_month, YYYY-MM, atau YYYY-MM-DD..YYYY-MM-DD.",
						},
					},
					"required": []string{},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "list_unpaid_invoices",
				Description: "Mengambil daftar invoice atau tagihan yang belum dibayar (payable, receivable, atau all).",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"direction": map[string]any{
							"type":        "string",
							"enum":        []string{"all", "payable", "receivable"},
							"description": "Arah tagihan: all (keduanya), payable (tagihan harus dibayar), atau receivable (piutang klien).",
						},
					},
					"required": []string{},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "get_cash_flow_forecast",
				Description: "Mengambil proyeksi/estimasi arus kas (cash flow) bulan depan beserta asumsi historis dan invoice jatuh tempo.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
					"required":   []string{},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "compare_spending",
				Description: "Membandingkan pengeluaran suatu periode dengan periode sebelumnya beserta kategori pemicu perubahan.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"period": map[string]any{
							"type":        "string",
							"description": "Periode opsional (default this_month): this_month, last_month, YYYY-MM, atau YYYY-MM-DD..YYYY-MM-DD.",
						},
					},
					"required": []string{},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "get_largest_transactions",
				Description: "Mengambil transaksi dengan nominal paling besar pada periode tertentu.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"period": map[string]any{
							"type":        "string",
							"description": "Periode opsional (default this_month): this_month, last_month, YYYY-MM, atau YYYY-MM-DD..YYYY-MM-DD.",
						},
						"type": map[string]any{
							"type":        "string",
							"enum":        []string{"all", "expense", "income"},
							"description": "Filter tipe transaksi: all, expense, atau income.",
						},
						"category": map[string]any{
							"type":        "string",
							"description": "Nama kategori opsional.",
						},
						"limit": map[string]any{
							"type":        "integer",
							"description": "Jumlah maksimum baris (1 sampai 20, default 5).",
						},
					},
					"required": []string{},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "get_unusual_spending",
				Description: "Mendeteksi pengeluaran menyimpang/tidak biasa dibanding pola historis beberapa bulan terakhir.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"period": map[string]any{
							"type":        "string",
							"description": "Periode opsional (default this_month): this_month, last_month, YYYY-MM, atau YYYY-MM-DD..YYYY-MM-DD.",
						},
						"category": map[string]any{
							"type":        "string",
							"description": "Nama kategori pengeluaran opsional.",
						},
					},
					"required": []string{},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "get_burn_rate",
				Description: "Mengambil burn rate pengeluaran harian, batas aman belanja per hari, ketahanan saldo, dan estimasi saldo akhir siklus berjalan (termasuk tagihan jatuh tempo).",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
					"required":   []string{},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "get_financial_health",
				Description: "Mengambil metrik kesehatan keuangan: ketahanan dana darurat (runway bulan), rasio utang terhadap pemasukan (DTI), dan rasio tabungan siklus berjalan.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
					"required":   []string{},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "get_alerts",
				Description: "Mengambil daftar peringatan dan pengingat aktif: pengingat catat transaksi harian, tagihan & piutang jatuh tempo, langganan jatuh tempo, dan alert kondisi cashflow.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
					"required":   []string{},
				},
			},
		},
	}
}

func validateToolPeriodKey(rawPeriod string, tctx *toolTurnContext, defaultPeriod string) (string, period.Range, string) {
	raw := strings.TrimSpace(rawPeriod)
	if raw == "" {
		raw = defaultPeriod
	}
	paydayDay := tctx.effectivePaydayDay()
	dateSrc := dateCheckSourceText(tctx)
	if phrase := period.ParseDatePhraseWithPayday(dateSrc, tctx.Now, tctx.Loc, paydayDay); phrase.Status == period.PhraseAmbiguous {
		return "", period.Range{}, "Frasa tanggal ambigu. Tanyakan tanggal pastinya ke user."
	}

	r, err := period.ParseWithPayday(raw, tctx.Loc, tctx.Now, paydayDay)
	if err != nil {
		return "", period.Range{}, "Format periode tidak valid. Gunakan this_month, last_month, YYYY-MM, atau YYYY-MM-DD..YYYY-MM-DD."
	}

	dr := period.DateRange{
		From: r.StartDate.In(tctx.Loc).Format("2006-01-02"),
		To:   r.EndDate.In(tctx.Loc).AddDate(0, 0, -1).Format("2006-01-02"),
	}
	if ok, reason := period.CheckDateRangeWithPayday(dr, dateSrc, tctx.Now, tctx.Loc, paydayDay); !ok {
		return "", period.Range{}, reason
	}
	return dr.PeriodKey(), r, ""
}

func resolveToolPeriodKey(rawPeriod string, tctx *toolTurnContext, defaultPeriod string) (string, period.Range, string) {
	tctx.ReadCalls++
	return validateToolPeriodKey(rawPeriod, tctx, defaultPeriod)
}

func executeGetBalances(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
) (string, bool, error) {
	tctx.ReadCalls++

	accounts, err := store.ListAccounts(ctx)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:     "balances",
		Balances: accounts,
	})

	var total int64
	compactCount := min(maxModelContextTxRows, len(accounts))
	compact := make([]map[string]any, 0, compactCount)
	for i, acc := range accounts {
		total += acc.Balance
		if i < compactCount {
			compact = append(compact, map[string]any{
				"id":      acc.ID,
				"name":    acc.Name,
				"type":    acc.Type,
				"balance": acc.Balance,
			})
		}
	}

	return mustJSON(map[string]any{
		"ok":       true,
		"resultId": resID,
		"count":    len(accounts),
		"total":    total,
		"accounts": compact,
		"hasData":  len(accounts) > 0,
	}), false, nil
}

func executeGetBudgetStatus(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, bool, error) {
	var args budgetStatusToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"ok": false, "reason": "Argumen JSON tidak valid."}), true, nil
	}

	periodKey, _, rejectReason := resolveToolPeriodKey(args.Period, tctx, "this_month")
	if rejectReason != "" {
		return mustJSON(map[string]any{"ok": false, "reason": rejectReason}), true, nil
	}

	data, err := store.BudgetStatus(ctx, periodKey)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:         "budget_status",
		BudgetStatus: &data,
	})
	payload := map[string]any{
		"ok":        true,
		"resultId":  resID,
		"period":    data.PeriodLabel,
		"hasBudget": data.Budget != nil,
		"hasData":   data.Budget != nil,
	}
	if data.Budget != nil {
		payload["spent"] = data.Budget.Spent
		payload["limit"] = data.Budget.OverallLimit
		payload["remaining"] = data.Budget.Remaining
	}
	return mustJSON(payload), false, nil
}

func executeListUnpaidInvoices(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, bool, error) {
	tctx.ReadCalls++

	var args unpaidInvoicesToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"ok": false, "reason": "Argumen JSON tidak valid."}), true, nil
	}

	dir := strings.ToLower(strings.TrimSpace(args.Direction))
	switch dir {
	case "", "all":
		dir = ""
	case "payable", "receivable":
	default:
		return mustJSON(map[string]any{
			"ok":     false,
			"reason": "Parameter direction harus all, payable, atau receivable.",
		}), true, nil
	}

	items, err := store.ListUnpaidInvoices(ctx, dir)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:     "unpaid_invoices",
		Invoices: items,
	})

	var total int64
	overdueCount := 0
	for _, inv := range items {
		total += inv.Amount
		if inv.IsOverdue {
			overdueCount++
		}
	}
	return mustJSON(map[string]any{
		"ok":           true,
		"resultId":     resID,
		"direction":    dir,
		"count":        len(items),
		"overdueCount": overdueCount,
		"total":        total,
		"hasData":      len(items) > 0,
	}), false, nil
}

func executeGetCashFlowForecast(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
) (string, bool, error) {
	tctx.ReadCalls++

	fc, err := store.CashFlowForecast(ctx)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:     "cash_flow_forecast",
		Forecast: &fc,
	})
	return mustJSON(map[string]any{
		"ok":               true,
		"resultId":         resID,
		"period":           fc.Period.Label,
		"estimatedIncome":  fc.EstimatedIncome,
		"estimatedExpense": fc.EstimatedExpense,
		"estimatedNet":     fc.EstimatedNet,
		"monthsAnalyzed":   fc.MonthsAnalyzed,
		"hasData":          true,
	}), false, nil
}

func executeCompareSpending(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, bool, error) {
	var args compareSpendingToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"ok": false, "reason": "Argumen JSON tidak valid."}), true, nil
	}

	periodKey, _, rejectReason := resolveToolPeriodKey(args.Period, tctx, "this_month")
	if rejectReason != "" {
		return mustJSON(map[string]any{"ok": false, "reason": rejectReason}), true, nil
	}

	comp, err := store.CompareSpending(ctx, periodKey)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:       "spending_comparison",
		Comparison: &comp,
	})
	return mustJSON(map[string]any{
		"ok":             true,
		"resultId":       resID,
		"period":         comp.Comparison.Period.Label,
		"previousPeriod": comp.Comparison.Previous.Label,
		"currentExpense": comp.Comparison.Current.Expense,
		"priorExpense":   comp.Comparison.Prior.Expense,
		"deltaExpense":   comp.Comparison.Delta.Expense,
		"hasData":        comp.Comparison.Current.Expense > 0 || comp.Comparison.Prior.Expense > 0,
	}), false, nil
}

func executeGetLargestTransactions(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, bool, error) {
	var args largestTxToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"ok": false, "reason": "Argumen JSON tidak valid."}), true, nil
	}

	periodKey, _, rejectReason := resolveToolPeriodKey(args.Period, tctx, "this_month")
	if rejectReason != "" {
		return mustJSON(map[string]any{"ok": false, "reason": rejectReason}), true, nil
	}

	txType := strings.ToLower(strings.TrimSpace(args.Type))
	switch txType {
	case "", "all":
		txType = ""
	case "expense", "income":
	default:
		return mustJSON(map[string]any{
			"ok":     false,
			"reason": "Parameter type harus all, expense, atau income.",
		}), true, nil
	}

	cat, catReason, catErr := resolveOptionalToolCategory(ctx, store, tctx, args.Category, txType == "expense")
	if catErr != nil {
		return "", false, catErr
	}
	if catReason != "" {
		return mustJSON(map[string]any{"ok": false, "reason": catReason}), true, nil
	}

	limit := args.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > maxModelContextTxRows {
		limit = maxModelContextTxRows
	}

	largest, err := store.LargestTransactions(ctx, periodKey, txType, cat, limit)
	if err != nil {
		return "", false, err
	}
	for _, item := range largest.Items {
		tctx.Observed[item.ID] = item
	}

	resID := tctx.record(toolResultEntry{
		Kind:    "largest_transactions",
		Largest: &largest,
	})
	catName := ""
	if cat != nil {
		catName = cat.Name
	}
	return mustJSON(map[string]any{
		"ok":       true,
		"resultId": resID,
		"period":   largest.Period.Label,
		"category": catName,
		"count":    len(largest.Items),
		"hasData":  len(largest.Items) > 0,
	}), false, nil
}

func executeGetUnusualSpending(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, bool, error) {
	var args unusualSpendingToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"ok": false, "reason": "Argumen JSON tidak valid."}), true, nil
	}

	periodKey, _, rejectReason := resolveToolPeriodKey(args.Period, tctx, "this_month")
	if rejectReason != "" {
		return mustJSON(map[string]any{"ok": false, "reason": rejectReason}), true, nil
	}

	cat, catReason, catErr := resolveOptionalToolCategory(ctx, store, tctx, args.Category, true)
	if catErr != nil {
		return "", false, catErr
	}
	if catReason != "" {
		return mustJSON(map[string]any{"ok": false, "reason": catReason}), true, nil
	}

	unusual, err := store.UnusualSpending(ctx, periodKey, cat)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:    "unusual_spending",
		Unusual: &unusual,
	})
	catName := ""
	if cat != nil {
		catName = cat.Name
	}
	return mustJSON(map[string]any{
		"ok":             true,
		"resultId":       resID,
		"period":         unusual.Period.Label,
		"category":       catName,
		"sufficientData": unusual.SufficientData,
		"findingCount":   len(unusual.Findings),
		"hasData":        unusual.SufficientData,
	}), false, nil
}

func executeGetBurnRate(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
) (string, bool, error) {
	tctx.ReadCalls++

	b, err := store.BurnRate(ctx)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:     "burn_rate",
		BurnRate: &b,
	})
	return mustJSON(map[string]any{
		"ok":                     true,
		"resultId":               resID,
		"period":                 b.Period.Label,
		"paydayDay":              b.PaydayDay,
		"nextPaydayDate":         b.NextPaydayDate,
		"daysElapsed":            b.DaysElapsed,
		"daysRemaining":          b.DaysRemaining,
		"currentBalance":         b.CurrentBalance,
		"periodExpense":          b.PeriodExpense,
		"scheduledPayables":      b.ScheduledPayables,
		"dailyBurnRate":          b.DailyBurnRate,
		"safeDailySpend":         b.SafeDailySpend,
		"projectedEndBalance":    b.ProjectedEndBalance,
		"daysUntilDepletion":     b.DaysUntilDepletion,
		"estimatedDepletionDate": b.EstimatedDepletionDate,
		"status":                 b.Status,
		"hasData":                true,
	}), false, nil
}

func executeGetFinancialHealth(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
) (string, bool, error) {
	tctx.ReadCalls++

	h, err := store.FinancialHealth(ctx)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:   "financial_health",
		Health: &h,
	})
	return mustJSON(map[string]any{
		"ok":              true,
		"resultId":        resID,
		"period":          h.Period.Label,
		"overallStatus":   h.OverallStatus,
		"sufficientData":  h.SufficientData,
		"completedCycles": h.CompletedCycles,
		"emergencyFund": map[string]any{
			"liquidBalance":         h.EmergencyFund.LiquidBalance,
			"averageMonthlyExpense": h.EmergencyFund.AverageMonthlyExpense,
			"runwayMonths":          h.EmergencyFund.RunwayMonths,
			"targetMonths":          h.EmergencyFund.TargetMonths,
			"recommendedFund":       h.EmergencyFund.RecommendedFund,
			"shortfall":             h.EmergencyFund.Shortfall,
			"status":                h.EmergencyFund.Status,
		},
		"debtRatio": map[string]any{
			"totalUnpaidPayables":  h.DebtRatio.TotalUnpaidPayables,
			"overduePayables":      h.DebtRatio.OverduePayables,
			"averageMonthlyIncome": h.DebtRatio.AverageMonthlyIncome,
			"debtToIncomeRatio":    h.DebtRatio.DebtToIncomeRatio,
			"status":               h.DebtRatio.Status,
		},
		"savingsRate": map[string]any{
			"periodNet": h.SavingsRate.PeriodNet,
			"rate":      h.SavingsRate.Rate,
			"status":    h.SavingsRate.Status,
		},
		"hasData": true,
	}), false, nil
}

func executeGetAlerts(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
) (string, bool, error) {
	tctx.ReadCalls++

	a, err := store.Alerts(ctx)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:   "alerts_summary",
		Alerts: &a,
	})

	limit := min(8, len(a.Items))
	compactItems := make([]map[string]any, 0, limit)
	for _, item := range a.Items[:limit] {
		row := map[string]any{
			"id":       item.ID,
			"category": item.Category,
			"severity": item.Severity,
			"title":    item.Title,
			"message":  capRunes(item.Message, 140),
		}
		if item.Amount != nil {
			row["amount"] = *item.Amount
		}
		if item.DueDate != nil {
			row["dueDate"] = *item.DueDate
		}
		compactItems = append(compactItems, row)
	}

	return mustJSON(map[string]any{
		"ok":             true,
		"resultId":       resID,
		"period":         a.Period.Label,
		"totalItems":     len(a.Items),
		"criticalCount":  a.CriticalCount,
		"warningCount":   a.WarningCount,
		"infoCount":      a.InfoCount,
		"loggedToday":    a.DailyLogging.LoggedToday,
		"cashflowStatus": a.Cashflow.Status,
		"items":          compactItems,
		"hasData":        true,
	}), false, nil
}

func renderDomainReadToolResult(entry toolResultEntry) (string, Card, bool) {
	switch entry.Kind {
	case "balances":
		reply, card := formatBalancesResult(entry.Balances)
		return reply, card, true
	case "budget_status":
		if entry.BudgetStatus == nil {
			return "", Card{}, true
		}
		reply, card := formatBudgetStatusResult(*entry.BudgetStatus)
		return reply, card, true
	case "unpaid_invoices":
		reply, card := formatUnpaidInvoicesResult(entry.Invoices)
		return reply, card, true
	case "cash_flow_forecast":
		if entry.Forecast == nil {
			return "", Card{}, true
		}
		reply, card := formatCashFlowForecastResult(*entry.Forecast)
		return reply, card, true
	case "burn_rate":
		if entry.BurnRate == nil {
			return "", Card{}, true
		}
		reply, card := formatBurnRateResult(*entry.BurnRate)
		return reply, card, true
	case "financial_health":
		if entry.Health == nil {
			return "", Card{}, true
		}
		reply, card := formatFinancialHealthResult(*entry.Health)
		return reply, card, true
	case "alerts_summary":
		if entry.Alerts == nil {
			return "", Card{}, true
		}
		reply, card := formatAlertsResult(*entry.Alerts)
		return reply, card, true
	case "spending_comparison":
		if entry.Comparison == nil {
			return "", Card{}, true
		}
		reply, card := formatSpendingComparisonResult(entry.Comparison.Comparison, entry.Comparison.Largest)
		return reply, card, true
	case "largest_transactions":
		if entry.Largest == nil {
			return "", Card{}, true
		}
		return formatLargestTransactionsReply(*entry.Largest), Card{
			Type:   "largest_transaction",
			Title:  "Transaksi terbesar",
			Period: &entry.Largest.Period,
			Items:  entry.Largest.Items,
		}, true
	case "unusual_spending":
		if entry.Unusual == nil {
			return "", Card{}, true
		}
		return formatUnusualSpendingReply(*entry.Unusual), Card{
			Type:    "unusual_spending",
			Title:   "Pengeluaran tidak biasa",
			Body:    "Analisis anomali pengeluaran pada " + entry.Unusual.Period.Label + ".",
			Period:  &entry.Unusual.Period,
			Unusual: entry.Unusual,
		}, true
	case "budget_proposal":
		if entry.Proposal == nil {
			return "", Card{}, true
		}
		p := entry.Proposal
		target := "budget keseluruhan"
		if p.CategoryName != "" {
			target = "alokasi budget kategori **" + p.CategoryName + "**"
		}
		periodNote := ""
		if p.PeriodLabel != "" {
			periodNote = " (" + p.PeriodLabel + ")"
		}
		body := fmt.Sprintf("Aku sudah menyiapkan proposal perubahan %s%s menjadi Rp%s. Perubahan baru berlaku setelah kamu setujui.",
			target, periodNote, formatRupiahPlain(p.Amount))
		return body, Card{
			Type:     "budget_proposal",
			Title:    "Usulan budget baru",
			Body:     "Setujui untuk menerapkan.",
			Proposal: &p.Proposal,
		}, true
	default:
		return "", Card{}, false
	}
}

func userAskedBudgetProposal(tctx *toolTurnContext) bool {
	if negatedWriteCommand(tctx.CurrentText, budgetProposalVerbRe) ||
		negatedWriteCommand(tctx.CurrentText, budgetNegateTargetRe) {
		return false
	}
	if asked(tctx.RequestText, budgetProposalVerbRe) {
		return true
	}
	return isBudgetProposalRequest(strings.ToLower(tctx.RequestText)) &&
		!negatedWriteCommand(tctx.RequestText, budgetProposalVerbRe) &&
		!negatedWriteCommand(tctx.RequestText, budgetNegateTargetRe)
}

func availableExpenseCategoriesHint(cats []CategoryDTO) string {
	names := make([]string, 0, len(cats))
	for _, c := range cats {
		if c.Kind != "expense" {
			continue
		}
		if name := strings.TrimSpace(c.Name); name != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}

func executeCreateBudgetProposal(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, string, error) {
	var args budgetProposalToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"done": false, "reason": "Argumen JSON tidak valid."}), "tool:create_budget_proposal:blocked", nil
	}

	if isSpeculativeQuestion(strings.ToLower(tctx.CurrentText)) {
		tctx.WriteBlocked = true
		return mustJSON(map[string]any{
			"done":   false,
			"reason": "Pertanyaan atau pengandaian tidak boleh membuat proposal budget.",
		}), "tool:create_budget_proposal:blocked", nil
	}
	if !userAskedBudgetProposal(tctx) {
		tctx.WriteBlocked = true
		return mustJSON(map[string]any{
			"done":   false,
			"reason": "User tidak meminta atau membatalkan usulan perubahan budget.",
		}), "tool:create_budget_proposal:blocked", nil
	}

	if _, hasAmt := parseAmountFromText(tctx.RequestText); !hasAmt {
		return mustJSON(map[string]any{
			"done":   false,
			"reason": "Nominal budget belum disebutkan user. Tanyakan nominalnya lewat finish.askUser.",
		}), "tool:create_budget_proposal:blocked", nil
	}
	if args.Amount <= 0 {
		return mustJSON(map[string]any{
			"done":   false,
			"reason": "Nominal budget harus lebih dari 0.",
		}), "tool:create_budget_proposal:blocked", nil
	}
	if single, ok := singleAmountFromText(tctx.RequestText); ok && args.Amount != single {
		return mustJSON(map[string]any{
			"done":   false,
			"reason": fmt.Sprintf("Nominal tidak cocok dengan teks user (Rp%s). Gunakan nominal sesuai teks user.", formatRupiahPlain(single)),
		}), "tool:create_budget_proposal:blocked", nil
	}

	periodKey, r, rejectReason := validateToolPeriodKey(args.Period, tctx, "this_month")
	if rejectReason != "" {
		return mustJSON(map[string]any{"done": false, "reason": rejectReason}), "tool:create_budget_proposal:blocked", nil
	}

	data, err := store.BudgetStatus(ctx, periodKey)
	if err != nil {
		return "", "", err
	}
	periodLabel := strings.TrimSpace(data.PeriodLabel)
	if periodLabel == "" {
		periodLabel = r.Label
	}
	if data.Budget == nil {
		return mustJSON(map[string]any{
			"done":   false,
			"reason": fmt.Sprintf("Belum ada budget aktif untuk %s. Sarankan membuat budget pertama di halaman Budget.", periodLabel),
		}), "tool:create_budget_proposal:blocked", nil
	}

	budget := data.Budget
	changes := BudgetChanges{OverallLimit: &args.Amount}
	targetKey := "overall"
	categoryName := ""

	cats, catErr := tctx.loadCategories(ctx, store)
	if catErr != nil {
		return "", "", catErr
	}
	cat, requestedName, categoryMentioned, categoryFound := selectBudgetProposalCategory(cats, args.Category, tctx.RequestText)
	if categoryMentioned {
		if !categoryFound {
			reason := fmt.Sprintf("Kategori pengeluaran %q tidak ditemukan.", requestedName)
			if avail := availableExpenseCategoriesHint(cats); avail != "" {
				reason = fmt.Sprintf("Kategori pengeluaran %q tidak ditemukan. Kategori yang tersedia: %s.", requestedName, avail)
			}
			return mustJSON(map[string]any{"done": false, "reason": reason}), "tool:create_budget_proposal:blocked", nil
		}

		allocations := make([]AllocationInput, 0, len(budget.Categories)+1)
		var allocated int64
		updated := false
		for _, existing := range budget.Categories {
			limit := existing.Limit
			if existing.CategoryID == cat.ID {
				limit = args.Amount
				updated = true
			}
			allocations = append(allocations, AllocationInput{CategoryID: existing.CategoryID, LimitAmount: limit})
			allocated += limit
		}
		if !updated {
			allocations = append(allocations, AllocationInput{CategoryID: cat.ID, LimitAmount: args.Amount})
			allocated += args.Amount
		}
		if allocated > budget.OverallLimit {
			return mustJSON(map[string]any{
				"done": false,
				"reason": fmt.Sprintf("Total alokasi kategori menjadi Rp%s, melebihi batas total budget Rp%s. Tanyakan nominal yang sesuai lewat finish.askUser.",
					formatRupiahPlain(allocated), formatRupiahPlain(budget.OverallLimit)),
			}), "tool:create_budget_proposal:blocked", nil
		}
		changes = BudgetChanges{Allocations: &allocations}
		targetKey = cat.ID
		categoryName = cat.Name
	}

	requestID := fmt.Sprintf("%s:budget_proposal:%s:%s:%d", tctx.MessageID, budget.ID, targetKey, args.Amount)
	if prev, exists := tctx.ExecutedWrites[requestID]; exists {
		return mustJSON(map[string]any{
			"done":     true,
			"skipped":  true,
			"resultId": prev.ResultID,
			"id":       prev.TargetID,
		}), "tool:create_budget_proposal:skipped", nil
	}

	rationale := sanitizePlainText(args.Rationale, 240)
	if rationale == "" {
		rationale = "Diusulkan lewat asisten"
	}
	proposal, skipped, err := store.CreateBudgetProposal(ctx, CreateProposalInput{
		BudgetID:  budget.ID,
		Changes:   changes,
		Rationale: &rationale,
	}, requestID)
	if err != nil {
		var domain *Error
		if errors.As(err, &domain) {
			return mustJSON(map[string]any{"done": false, "reason": domain.Message}), "tool:create_budget_proposal:blocked", nil
		}
		return "", "", err
	}

	resID := tctx.record(toolResultEntry{
		Kind: "budget_proposal",
		Proposal: &toolBudgetProposalResult{
			Proposal:     proposal,
			PeriodLabel:  periodLabel,
			CategoryName: categoryName,
			Amount:       args.Amount,
			Skipped:      skipped,
		},
	})
	tctx.ExecutedWrites[requestID] = toolWriteRecord{
		ResultID: resID,
		Action:   "budget_proposal",
		TargetID: proposal.ID,
	}
	tag := "tool:create_budget_proposal"
	if skipped {
		tag = "tool:create_budget_proposal:skipped"
	}
	return mustJSON(map[string]any{
		"done":     true,
		"skipped":  skipped,
		"resultId": resID,
		"id":       proposal.ID,
		"period":   periodLabel,
		"category": categoryName,
		"amount":   args.Amount,
	}), tag, nil
}
