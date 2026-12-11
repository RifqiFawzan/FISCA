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

const (
	defaultDailyReminderHour = 20
	defaultBillReminderDays  = 3
	minExpenseSpikeDelta     = 100_000
	minExpenseSpikePercent   = 125
)

// AlertItemDTO represents one actionable reminder or financial alert.
type AlertItemDTO struct {
	ID          string  `json:"id"`
	Category    string  `json:"category"`
	Severity    string  `json:"severity"`
	Title       string  `json:"title"`
	Message     string  `json:"message"`
	ActionLabel string  `json:"actionLabel"`
	ActionHref  string  `json:"actionHref"`
	Amount      *int64  `json:"amount"`
	Count       *int    `json:"count"`
	DueDate     *string `json:"dueDate"`
}

// DailyLoggingStatusDTO summarizes daily logging activity in the user's timezone.
type DailyLoggingStatusDTO struct {
	Enabled          bool    `json:"enabled"`
	ReminderHour     int     `json:"reminderHour"`
	LoggedToday      bool    `json:"loggedToday"`
	TodayCount       int64   `json:"todayCount"`
	LastLoggedAt     *string `json:"lastLoggedAt"`
	DaysSinceLastLog *int    `json:"daysSinceLastLog"`
	ShouldRemind     bool    `json:"shouldRemind"`
}

// DebtReminderSummaryDTO summarizes overdue and upcoming payables, receivables, and subscriptions.
type DebtReminderSummaryDTO struct {
	WindowDays             int   `json:"windowDays"`
	OverduePayableCount    int   `json:"overduePayableCount"`
	OverduePayableTotal    int64 `json:"overduePayableTotal"`
	DueSoonPayableCount    int   `json:"dueSoonPayableCount"`
	DueSoonPayableTotal    int64 `json:"dueSoonPayableTotal"`
	OverdueReceivableCount int   `json:"overdueReceivableCount"`
	OverdueReceivableTotal int64 `json:"overdueReceivableTotal"`
	DueSoonReceivableCount int   `json:"dueSoonReceivableCount"`
	DueSoonReceivableTotal int64 `json:"dueSoonReceivableTotal"`
	DueSubscriptionCount   int   `json:"dueSubscriptionCount"`
	DueSubscriptionTotal   int64 `json:"dueSubscriptionTotal"`
}

// CashflowAlertSummaryDTO reports active-cycle cashflow health and burn-rate metrics.
type CashflowAlertSummaryDTO struct {
	Enabled             bool   `json:"enabled"`
	Status              string `json:"status"`
	PeriodIncome        int64  `json:"periodIncome"`
	PeriodExpense       int64  `json:"periodExpense"`
	PeriodNet           int64  `json:"periodNet"`
	ProjectedEndBalance int64  `json:"projectedEndBalance"`
	DailyBurnRate       int64  `json:"dailyBurnRate"`
	SafeDailySpend      int64  `json:"safeDailySpend"`
}

// AlertsSummaryDTO aggregates daily logging reminders, debt/receivable alerts,
// and cashflow distress warnings into one server-computed payload.
type AlertsSummaryDTO struct {
	GeneratedAt   string                  `json:"generatedAt"`
	Period        PeriodDTO               `json:"period"`
	CriticalCount int                     `json:"criticalCount"`
	WarningCount  int                     `json:"warningCount"`
	InfoCount     int                     `json:"infoCount"`
	DailyLogging  DailyLoggingStatusDTO   `json:"dailyLogging"`
	DebtSummary   DebtReminderSummaryDTO  `json:"debtSummary"`
	Cashflow      CashflowAlertSummaryDTO `json:"cashflow"`
	Items         []AlertItemDTO          `json:"items"`
}

type alertPrefs struct {
	DailyReminderEnabled bool
	DailyReminderHour    int
	BillReminderDays     int
	CashflowAlertEnabled bool
}

type dueBucket struct {
	count             int
	total             int64
	earliestDueDate   string
	earliestDays      int
	firstCounterparty string
}

func (b *dueBucket) add(amount int64, dueDate string, days int, counterparty string) {
	if b.count == 0 || days < b.earliestDays {
		b.earliestDays = days
		b.earliestDueDate = dueDate
		b.firstCounterparty = counterparty
	}
	b.count++
	b.total += amount
}

func normalizeReminderHour(hour int) int {
	if hour < 0 || hour > 23 {
		return defaultDailyReminderHour
	}
	return hour
}

func normalizeBillReminderDays(days int) int {
	if days < 1 || days > 14 {
		return defaultBillReminderDays
	}
	return days
}

// Alerts builds deterministic daily logging, debt/receivable, subscription,
// and cashflow distress alerts from live database state and user preferences.
func (s *Service) Alerts(ctx context.Context, q *generated.Queries, userID uuid.UUID) (AlertsSummaryDTO, error) {
	user, err := q.GetUserByID(ctx, pgUUIDValue(userID))
	if err != nil {
		return AlertsSummaryDTO{}, mapDBError(err)
	}

	tz := strings.TrimSpace(user.Timezone)
	if tz == "" {
		tz = "Asia/Jakarta"
	}
	loc := period.Location(tz)
	paydayDay := period.NormalizePayday(int(user.PaydayDay))
	prefs := alertPrefs{
		DailyReminderEnabled: user.DailyReminderEnabled,
		DailyReminderHour:    normalizeReminderHour(int(user.DailyReminderHour)),
		BillReminderDays:     normalizeBillReminderDays(int(user.BillReminderDays)),
		CashflowAlertEnabled: user.CashflowAlertEnabled,
	}

	now := s.Now()
	activeCycle := period.CurrentCycle(loc, now, paydayDay)
	prevCycle := period.ShiftCycle(activeCycle, -1, loc, paydayDay)
	todayStart := midnightIn(now, loc)
	todayEnd := todayStart.AddDate(0, 0, 1)

	var (
		accounts      []AccountDTO
		unpaidRows    []generated.Invoice
		subscriptions []SubscriptionDTO
		currentTotals SummaryDTO
		prevTotals    SummaryDTO
		activity      generated.GetDailyLoggingActivityRow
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
			subscriptions, err = s.ListSubscriptions(gctx, q, userID)
			return err
		},
		func(gctx context.Context) error {
			var err error
			currentTotals, err = totalsFor(gctx, q, userID, activeCycle)
			return err
		},
		func(gctx context.Context) error {
			var err error
			prevTotals, err = totalsFor(gctx, q, userID, prevCycle)
			return err
		},
		func(gctx context.Context) error {
			var err error
			activity, err = q.GetDailyLoggingActivity(gctx, generated.GetDailyLoggingActivityParams{
				TodayStart: timeStampValue(todayStart),
				TodayEnd:   timeStampValue(todayEnd),
				UserID:     pgUUIDValue(userID),
			})
			return mapDBError(err)
		},
	); err != nil {
		return AlertsSummaryDTO{}, err
	}

	nowLocal := now.In(loc)
	unpaidInvoices := make([]InvoiceDTO, 0, len(unpaidRows))
	for _, row := range unpaidRows {
		unpaidInvoices = append(unpaidInvoices, invoiceDTO(row, nowLocal, nil))
	}

	var lastLoggedAt *time.Time
	if activity.LastOccurredAt.Valid {
		t := timestamp(activity.LastOccurredAt)
		lastLoggedAt = &t
	}

	return buildAlerts(
		activeCycle,
		paydayDay,
		prefs,
		accounts,
		currentTotals,
		prevTotals,
		unpaidInvoices,
		subscriptions,
		activity.TodayCount,
		lastLoggedAt,
		now,
		loc,
	), nil
}

func buildAlerts(
	cycle period.Range,
	paydayDay int,
	prefs alertPrefs,
	accounts []AccountDTO,
	currentTotals SummaryDTO,
	prevTotals SummaryDTO,
	unpaidInvoices []InvoiceDTO,
	subscriptions []SubscriptionDTO,
	todayCount int64,
	lastLoggedAt *time.Time,
	now time.Time,
	loc *time.Location,
) AlertsSummaryDTO {
	if loc == nil {
		loc = period.Location("")
	}
	paydayDay = period.NormalizePayday(paydayDay)
	prefs.DailyReminderHour = normalizeReminderHour(prefs.DailyReminderHour)
	prefs.BillReminderDays = normalizeBillReminderDays(prefs.BillReminderDays)

	nowLocal := now.In(loc)
	today := midnightIn(now, loc)

	items := make([]AlertItemDTO, 0)

	dailyStatus, dailyItem := buildDailyLoggingAlert(prefs, todayCount, lastLoggedAt, nowLocal, today, loc)
	if dailyItem != nil {
		items = append(items, *dailyItem)
	}

	debtSummary, debtItems := buildDebtAndSubscriptionAlerts(prefs.BillReminderDays, unpaidInvoices, subscriptions, today, loc)
	items = append(items, debtItems...)

	burn := buildBurnRate(cycle, paydayDay, accounts, currentTotals.Expense, unpaidInvoices, now, loc)
	cashflowSummary, cashflowItems := buildCashflowAlerts(prefs.CashflowAlertEnabled, cycle, currentTotals, prevTotals, burn, loc)
	items = append(items, cashflowItems...)

	sort.SliceStable(items, func(i, j int) bool {
		si, sj := alertSeverityRank(items[i].Severity), alertSeverityRank(items[j].Severity)
		if si != sj {
			return si < sj
		}
		return alertCategoryRank(items[i].Category) < alertCategoryRank(items[j].Category)
	})

	var criticalCount, warningCount, infoCount int
	for _, item := range items {
		switch item.Severity {
		case "critical":
			criticalCount++
		case "warning":
			warningCount++
		default:
			infoCount++
		}
	}

	return AlertsSummaryDTO{
		GeneratedAt:   now.UTC().Format(time.RFC3339),
		Period:        periodDTO(cycle),
		CriticalCount: criticalCount,
		WarningCount:  warningCount,
		InfoCount:     infoCount,
		DailyLogging:  dailyStatus,
		DebtSummary:   debtSummary,
		Cashflow:      cashflowSummary,
		Items:         items,
	}
}

func buildDailyLoggingAlert(
	prefs alertPrefs,
	todayCount int64,
	lastLoggedAt *time.Time,
	nowLocal time.Time,
	today time.Time,
	loc *time.Location,
) (DailyLoggingStatusDTO, *AlertItemDTO) {
	loggedToday := todayCount > 0

	var lastLoggedStr *string
	if lastLoggedAt != nil {
		formatted := lastLoggedAt.In(loc).Format(time.RFC3339)
		lastLoggedStr = &formatted
	}

	var daysSinceLastLog *int
	if loggedToday {
		zero := 0
		daysSinceLastLog = &zero
	} else if lastLoggedAt != nil {
		days := max(0, calendarDaysBetween(midnightIn(*lastLoggedAt, loc), today))
		daysSinceLastLog = &days
	}

	shouldRemind := prefs.DailyReminderEnabled &&
		!loggedToday &&
		(nowLocal.Hour() >= prefs.DailyReminderHour || daysSinceLastLog == nil || *daysSinceLastLog >= 2)

	status := DailyLoggingStatusDTO{
		Enabled:          prefs.DailyReminderEnabled,
		ReminderHour:     prefs.DailyReminderHour,
		LoggedToday:      loggedToday,
		TodayCount:       todayCount,
		LastLoggedAt:     lastLoggedStr,
		DaysSinceLastLog: daysSinceLastLog,
		ShouldRemind:     shouldRemind,
	}

	if !shouldRemind {
		return status, nil
	}

	severity := "info"
	title := "Belum ada catatan transaksi hari ini"
	var message string
	switch {
	case daysSinceLastLog == nil:
		message = "Belum ada transaksi tercatat. Catat pemasukan atau pengeluaran pertama hari ini agar saldo tetap akurat."
	case *daysSinceLastLog >= 3:
		severity = "warning"
		title = fmt.Sprintf("Sudah %d hari belum mencatat transaksi", *daysSinceLastLog)
		message = fmt.Sprintf("Terakhir kali kamu mencatat transaksi %d hari lalu. Catat transaksi hari ini agar laporan tetap lengkap.", *daysSinceLastLog)
	case *daysSinceLastLog == 2:
		message = "Terakhir kali kamu mencatat transaksi 2 hari lalu. Luangkan sebentar untuk mencatat transaksi hari ini."
	default:
		message = fmt.Sprintf("Sudah melewati pukul %02d:00 tanpa catatan hari ini. Catat pengeluaran atau pemasukan jika ada.", prefs.DailyReminderHour)
	}

	item := AlertItemDTO{
		ID:          "daily_log:" + today.Format(invoiceDateLayout),
		Category:    "daily_logging",
		Severity:    severity,
		Title:       title,
		Message:     message,
		ActionLabel: "Catat transaksi",
		ActionHref:  "/assistant",
	}
	return status, &item
}

func buildDebtAndSubscriptionAlerts(
	windowDays int,
	unpaidInvoices []InvoiceDTO,
	subscriptions []SubscriptionDTO,
	today time.Time,
	loc *time.Location,
) (DebtReminderSummaryDTO, []AlertItemDTO) {
	var (
		payableOverdue    dueBucket
		payableDueSoon    dueBucket
		receivableOverdue dueBucket
		receivableDueSoon dueBucket
		subDue            dueBucket
	)

	for _, inv := range unpaidInvoices {
		if inv.Status != "" && inv.Status != "unpaid" {
			continue
		}
		if inv.Direction != "payable" && inv.Direction != "receivable" {
			continue
		}
		due, err := time.ParseInLocation(invoiceDateLayout, inv.DueDate, loc)
		if err != nil {
			continue
		}
		days := calendarDaysBetween(today, due)
		switch {
		case inv.Direction == "payable" && days < 0:
			payableOverdue.add(inv.Amount, inv.DueDate, days, inv.Counterparty)
		case inv.Direction == "payable" && days <= windowDays:
			payableDueSoon.add(inv.Amount, inv.DueDate, days, inv.Counterparty)
		case inv.Direction == "receivable" && days < 0:
			receivableOverdue.add(inv.Amount, inv.DueDate, days, inv.Counterparty)
		case inv.Direction == "receivable" && days <= windowDays:
			receivableDueSoon.add(inv.Amount, inv.DueDate, days, inv.Counterparty)
		}
	}

	for _, sub := range subscriptions {
		due, err := time.ParseInLocation(invoiceDateLayout, sub.DueDate, loc)
		if err != nil {
			continue
		}
		days := calendarDaysBetween(today, due)
		if days <= windowDays {
			subDue.add(sub.Amount, sub.DueDate, days, sub.Name)
		}
	}

	summary := DebtReminderSummaryDTO{
		WindowDays:             windowDays,
		OverduePayableCount:    payableOverdue.count,
		OverduePayableTotal:    payableOverdue.total,
		DueSoonPayableCount:    payableDueSoon.count,
		DueSoonPayableTotal:    payableDueSoon.total,
		OverdueReceivableCount: receivableOverdue.count,
		OverdueReceivableTotal: receivableOverdue.total,
		DueSoonReceivableCount: receivableDueSoon.count,
		DueSoonReceivableTotal: receivableDueSoon.total,
		DueSubscriptionCount:   subDue.count,
		DueSubscriptionTotal:   subDue.total,
	}

	items := make([]AlertItemDTO, 0, 5)

	if payableOverdue.count > 0 {
		items = append(items, invoiceDueAlert(
			"payable_overdue", "payable", "critical", payableOverdue,
			fmt.Sprintf("Tagihan %s lewat jatuh tempo", payableOverdue.firstCounterparty),
			fmt.Sprintf("%d tagihan lewat jatuh tempo", payableOverdue.count),
			fmt.Sprintf("Total Rp%s sudah melewati jatuh tempo (terlama %s). Segera lunasi atau perbarui status tagihan.", formatRupiahPlain(payableOverdue.total), shortIndoDateString(payableOverdue.earliestDueDate, loc)),
			"Kelola tagihan", "/invoices",
		))
	}

	if payableDueSoon.count > 0 {
		msg := fmt.Sprintf("Total Rp%s akan jatuh tempo dalam %d hari (terdekat %s).", formatRupiahPlain(payableDueSoon.total), payableDueSoon.earliestDays, shortIndoDateString(payableDueSoon.earliestDueDate, loc))
		if payableDueSoon.earliestDays == 0 {
			msg = fmt.Sprintf("Total Rp%s jatuh tempo hari ini. Siapkan pembayaran sebelum melewati tenggat.", formatRupiahPlain(payableDueSoon.total))
		}
		items = append(items, invoiceDueAlert(
			"payable_due_soon", "payable", "warning", payableDueSoon,
			fmt.Sprintf("Tagihan %s segera jatuh tempo", payableDueSoon.firstCounterparty),
			fmt.Sprintf("%d tagihan segera jatuh tempo", payableDueSoon.count),
			msg,
			"Kelola tagihan", "/invoices",
		))
	}

	if receivableOverdue.count > 0 {
		items = append(items, invoiceDueAlert(
			"receivable_overdue", "receivable", "warning", receivableOverdue,
			fmt.Sprintf("Piutang %s lewat jatuh tempo", receivableOverdue.firstCounterparty),
			fmt.Sprintf("%d piutang lewat jatuh tempo", receivableOverdue.count),
			fmt.Sprintf("Total Rp%s belum diterima melewati jatuh tempo (terlama %s). Tindak lanjuti penagihan.", formatRupiahPlain(receivableOverdue.total), shortIndoDateString(receivableOverdue.earliestDueDate, loc)),
			"Cek piutang", "/invoices",
		))
	}

	if receivableDueSoon.count > 0 {
		msg := fmt.Sprintf("Total Rp%s jatuh tempo dalam %d hari (terdekat %s).", formatRupiahPlain(receivableDueSoon.total), receivableDueSoon.earliestDays, shortIndoDateString(receivableDueSoon.earliestDueDate, loc))
		if receivableDueSoon.earliestDays == 0 {
			msg = fmt.Sprintf("Total Rp%s jatuh tempo hari ini. Catat pelunasan saat dana sudah diterima.", formatRupiahPlain(receivableDueSoon.total))
		}
		items = append(items, invoiceDueAlert(
			"receivable_due_soon", "receivable", "info", receivableDueSoon,
			fmt.Sprintf("Piutang %s jatuh tempo dekat", receivableDueSoon.firstCounterparty),
			fmt.Sprintf("%d piutang jatuh tempo dalam %d hari", receivableDueSoon.count, windowDays),
			msg,
			"Cek piutang", "/invoices",
		))
	}

	if subDue.count > 0 {
		sev := "info"
		if subDue.earliestDays <= 0 {
			sev = "warning"
		}
		var msg string
		switch {
		case subDue.earliestDays < 0:
			msg = fmt.Sprintf("Total Rp%s untuk %d langganan termasuk yang melewati tanggal tagih (%s). Perbarui tanggal atau catat pengeluarannya.", formatRupiahPlain(subDue.total), subDue.count, shortIndoDateString(subDue.earliestDueDate, loc))
		case subDue.earliestDays == 0:
			msg = fmt.Sprintf("Total Rp%s untuk %d langganan jatuh tempo hari ini.", formatRupiahPlain(subDue.total), subDue.count)
		default:
			msg = fmt.Sprintf("Total Rp%s untuk %d langganan jatuh tempo dalam %d hari (terdekat %s).", formatRupiahPlain(subDue.total), subDue.count, subDue.earliestDays, shortIndoDateString(subDue.earliestDueDate, loc))
		}
		items = append(items, invoiceDueAlert(
			"subscription_due", "subscription", sev, subDue,
			fmt.Sprintf("Langganan %s jatuh tempo", subDue.firstCounterparty),
			fmt.Sprintf("%d langganan perlu diperiksa", subDue.count),
			msg,
			"Kelola langganan", "/subscriptions",
		))
	}

	return summary, items
}

func invoiceDueAlert(
	id, category, severity string,
	b dueBucket,
	singleTitle, multiTitle, message, actionLabel, actionHref string,
) AlertItemDTO {
	title := multiTitle
	if b.count == 1 {
		title = singleTitle
	}
	amt := b.total
	cnt := b.count
	due := b.earliestDueDate
	return AlertItemDTO{
		ID:          id,
		Category:    category,
		Severity:    severity,
		Title:       title,
		Message:     message,
		ActionLabel: actionLabel,
		ActionHref:  actionHref,
		Amount:      &amt,
		Count:       &cnt,
		DueDate:     &due,
	}
}

func buildCashflowAlerts(
	enabled bool,
	cycle period.Range,
	currentTotals SummaryDTO,
	prevTotals SummaryDTO,
	burn *BurnRateDTO,
	loc *time.Location,
) (CashflowAlertSummaryDTO, []AlertItemDTO) {
	summary := CashflowAlertSummaryDTO{
		Enabled:       enabled,
		Status:        "healthy",
		PeriodIncome:  currentTotals.Income,
		PeriodExpense: currentTotals.Expense,
		PeriodNet:     currentTotals.Net,
	}
	if burn != nil {
		summary.ProjectedEndBalance = burn.ProjectedEndBalance
		summary.DailyBurnRate = burn.DailyBurnRate
		summary.SafeDailySpend = burn.SafeDailySpend
	}

	if !enabled {
		return summary, nil
	}

	items := make([]AlertItemDTO, 0, 4)

	if currentTotals.Income > 0 && currentTotals.Net < 0 {
		deficit := -currentTotals.Net
		items = append(items, AlertItemDTO{
			ID:          "cashflow_deficit",
			Category:    "cashflow",
			Severity:    "critical",
			Title:       "Arus kas siklus ini defisit",
			Message:     fmt.Sprintf("Pengeluaran (Rp%s) sudah melebihi pemasukan (Rp%s) sebesar Rp%s.", formatRupiahPlain(currentTotals.Expense), formatRupiahPlain(currentTotals.Income), formatRupiahPlain(deficit)),
			ActionLabel: "Lihat laporan",
			ActionHref:  "/reports",
			Amount:      &deficit,
		})
	}

	if burn != nil {
		switch burn.Status {
		case "deficit":
			amt := burn.ProjectedEndBalance
			msg := fmt.Sprintf("Pada laju Rp%s/hari, estimasi saldo akhir siklus menjadi minus Rp%s sebelum %s.", formatRupiahPlain(burn.DailyBurnRate), formatRupiahPlain(-burn.ProjectedEndBalance), shortIndoDate(midnightIn(cycle.EndDate, loc)))
			if burn.CurrentBalance <= 0 {
				msg = fmt.Sprintf("Saldo aktif saat ini Rp%s dengan laju pengeluaran Rp%s/hari.", formatRupiahPlain(burn.CurrentBalance), formatRupiahPlain(burn.DailyBurnRate))
			}
			items = append(items, AlertItemDTO{
				ID:          "cashflow_burn_deficit",
				Category:    "cashflow",
				Severity:    "critical",
				Title:       "Saldo berisiko habis sebelum gajian",
				Message:     msg,
				ActionLabel: "Tinjau burn rate",
				ActionHref:  "/reports#burn-rate",
				Amount:      &amt,
			})
		case "tight":
			amt := burn.ProjectedEndBalance
			items = append(items, AlertItemDTO{
				ID:          "cashflow_burn_tight",
				Category:    "cashflow",
				Severity:    "warning",
				Title:       "Saldo akhir siklus diperkirakan menipis",
				Message:     fmt.Sprintf("Estimasi sisa saldo akhir siklus Rp%s dengan batas aman Rp%s/hari untuk %d hari tersisa.", formatRupiahPlain(burn.ProjectedEndBalance), formatRupiahPlain(burn.SafeDailySpend), burn.DaysRemaining),
				ActionLabel: "Tinjau burn rate",
				ActionHref:  "/reports#burn-rate",
				Amount:      &amt,
			})
		}
	}

	if prevTotals.Expense > 0 &&
		currentTotals.Expense-prevTotals.Expense >= minExpenseSpikeDelta &&
		currentTotals.Expense*100 >= prevTotals.Expense*minExpenseSpikePercent {
		delta := currentTotals.Expense - prevTotals.Expense
		pct := (delta * 100) / prevTotals.Expense
		items = append(items, AlertItemDTO{
			ID:          "cashflow_expense_spike",
			Category:    "cashflow",
			Severity:    "warning",
			Title:       fmt.Sprintf("Pengeluaran naik %d%% dibanding siklus lalu", pct),
			Message:     fmt.Sprintf("Total pengeluaran siklus ini (Rp%s) lebih tinggi Rp%s dibanding siklus lalu (Rp%s).", formatRupiahPlain(currentTotals.Expense), formatRupiahPlain(delta), formatRupiahPlain(prevTotals.Expense)),
			ActionLabel: "Bandingkan pengeluaran",
			ActionHref:  "/reports",
			Amount:      &delta,
		})
	}

	for _, item := range items {
		if item.Severity == "critical" {
			summary.Status = "critical"
			break
		}
		if item.Severity == "warning" {
			summary.Status = "warning"
		}
	}

	return summary, items
}

func shortIndoDateString(ymd string, loc *time.Location) string {
	parsed, err := time.ParseInLocation(invoiceDateLayout, ymd, loc)
	if err != nil {
		return ymd
	}
	return shortIndoDate(parsed)
}

func alertSeverityRank(sev string) int {
	switch sev {
	case "critical":
		return 0
	case "warning":
		return 1
	default:
		return 2
	}
}

func alertCategoryRank(cat string) int {
	switch cat {
	case "cashflow":
		return 0
	case "payable":
		return 1
	case "receivable":
		return 2
	case "subscription":
		return 3
	default:
		return 4
	}
}
