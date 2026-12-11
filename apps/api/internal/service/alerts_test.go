package service

import (
	"strings"
	"testing"
	"time"

	"github.com/fisca-app/fisca/apps/api/internal/period"
)

func TestBuildAlertsDailyLogging(t *testing.T) {
	loc := period.Location("Asia/Jakarta")
	nowMorning := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
	nowEvening := time.Date(2026, time.December, 11, 21, 0, 0, 0, loc)
	cycle := period.CurrentCycle(loc, nowMorning, 1)
	accounts := []AccountDTO{{Balance: 10_000_000}}
	prefs := alertPrefs{DailyReminderEnabled: true, DailyReminderHour: 20, BillReminderDays: 3, CashflowAlertEnabled: true}

	t.Run("logged_today_emits_no_daily_reminder", func(t *testing.T) {
		last := nowMorning.Add(-1 * time.Hour)
		got := buildAlerts(cycle, 1, prefs, accounts, SummaryDTO{}, SummaryDTO{}, nil, nil, 1, &last, nowEvening, loc)
		if !got.DailyLogging.LoggedToday || got.DailyLogging.ShouldRemind || len(got.Items) != 0 {
			t.Fatalf("unexpected alert for logged today: %+v items=%+v", got.DailyLogging, got.Items)
		}
		if got.Items == nil {
			t.Fatal("items slice must be non-nil")
		}
	})

	t.Run("yesterday_log_before_reminder_hour_waits", func(t *testing.T) {
		yesterday := time.Date(2026, time.December, 10, 18, 0, 0, 0, loc)
		got := buildAlerts(cycle, 1, prefs, accounts, SummaryDTO{}, SummaryDTO{}, nil, nil, 0, &yesterday, nowMorning, loc)
		if got.DailyLogging.ShouldRemind || len(got.Items) != 0 {
			t.Fatalf("should not remind before hour when logged yesterday: %+v", got.Items)
		}
	})

	t.Run("yesterday_log_past_reminder_hour_emits_info", func(t *testing.T) {
		yesterday := time.Date(2026, time.December, 10, 18, 0, 0, 0, loc)
		got := buildAlerts(cycle, 1, prefs, accounts, SummaryDTO{}, SummaryDTO{}, nil, nil, 0, &yesterday, nowEvening, loc)
		if !got.DailyLogging.ShouldRemind || len(got.Items) != 1 {
			t.Fatalf("expected 1 reminder past hour, got %+v", got.Items)
		}
		if got.Items[0].Severity != "info" || got.Items[0].Category != "daily_logging" {
			t.Fatalf("unexpected daily alert: %+v", got.Items[0])
		}
		assertCleanAlertCopy(t, got)
	})

	t.Run("three_day_gap_emits_warning_even_in_morning", func(t *testing.T) {
		threeDaysAgo := time.Date(2026, time.December, 8, 12, 0, 0, 0, loc)
		got := buildAlerts(cycle, 1, prefs, accounts, SummaryDTO{}, SummaryDTO{}, nil, nil, 0, &threeDaysAgo, nowMorning, loc)
		if !got.DailyLogging.ShouldRemind || got.DailyLogging.DaysSinceLastLog == nil || *got.DailyLogging.DaysSinceLastLog != 3 {
			t.Fatalf("daysSinceLastLog = %v, shouldRemind = %v", got.DailyLogging.DaysSinceLastLog, got.DailyLogging.ShouldRemind)
		}
		if len(got.Items) != 1 || got.Items[0].Severity != "warning" {
			t.Fatalf("expected 1 warning item, got %+v", got.Items)
		}
		assertCleanAlertCopy(t, got)
	})

	t.Run("brand_new_user_with_nil_last_log_emits_info", func(t *testing.T) {
		got := buildAlerts(cycle, 1, prefs, accounts, SummaryDTO{}, SummaryDTO{}, nil, nil, 0, nil, nowMorning, loc)
		if !got.DailyLogging.ShouldRemind || got.DailyLogging.DaysSinceLastLog != nil {
			t.Fatalf("expected nil daysSinceLastLog & shouldRemind=true, got %+v", got.DailyLogging)
		}
		if len(got.Items) != 1 || got.Items[0].Severity != "info" {
			t.Fatalf("expected 1 info item, got %+v", got.Items)
		}
	})

	t.Run("disabled_daily_reminder_stays_quiet", func(t *testing.T) {
		disabled := prefs
		disabled.DailyReminderEnabled = false
		got := buildAlerts(cycle, 1, disabled, accounts, SummaryDTO{}, SummaryDTO{}, nil, nil, 0, nil, nowEvening, loc)
		if got.DailyLogging.ShouldRemind || len(got.Items) != 0 {
			t.Fatalf("disabled daily reminder emitted items: %+v", got.Items)
		}
	})
}

func TestBuildAlertsDebtAndSubscriptions(t *testing.T) {
	loc := period.Location("Asia/Jakarta")
	now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
	cycle := period.CurrentCycle(loc, now, 1)
	last := now
	accounts := []AccountDTO{{Balance: 20_000_000}}
	prefs := alertPrefs{DailyReminderEnabled: true, DailyReminderHour: 20, BillReminderDays: 3, CashflowAlertEnabled: true}

	invoices := []InvoiceDTO{
		{Direction: "payable", Status: "unpaid", Counterparty: "PLN", DueDate: "2026-12-09", Amount: 350_000},
		{Direction: "payable", Status: "unpaid", Counterparty: "Kos", DueDate: "2026-12-13", Amount: 1_500_000},
		{Direction: "payable", Status: "unpaid", Counterparty: "Jauh", DueDate: "2026-12-20", Amount: 900_000},
		{Direction: "payable", Status: "paid", Counterparty: "Lunas", DueDate: "2026-12-08", Amount: 500_000},
		{Direction: "receivable", Status: "unpaid", Counterparty: "PT Lama", DueDate: "2026-12-10", Amount: 2_000_000},
		{Direction: "receivable", Status: "unpaid", Counterparty: "Klien Baru", DueDate: "2026-12-11", Amount: 1_200_000},
	}
	subs := []SubscriptionDTO{
		{ID: "s1", SubscriptionInput: SubscriptionInput{Name: "Cloud", Amount: 150_000, DueDate: "2026-12-11", Cycle: "monthly"}},
		{ID: "s2", SubscriptionInput: SubscriptionInput{Name: "Music", Amount: 55_000, DueDate: "2026-12-25", Cycle: "monthly"}},
	}

	got := buildAlerts(cycle, 1, prefs, accounts, SummaryDTO{}, SummaryDTO{}, invoices, subs, 1, &last, now, loc)
	ds := got.DebtSummary
	if ds.OverduePayableCount != 1 || ds.OverduePayableTotal != 350_000 ||
		ds.DueSoonPayableCount != 1 || ds.DueSoonPayableTotal != 1_500_000 ||
		ds.OverdueReceivableCount != 1 || ds.OverdueReceivableTotal != 2_000_000 ||
		ds.DueSoonReceivableCount != 1 || ds.DueSoonReceivableTotal != 1_200_000 ||
		ds.DueSubscriptionCount != 1 || ds.DueSubscriptionTotal != 150_000 {
		t.Fatalf("unexpected debtSummary: %+v", ds)
	}

	if len(got.Items) != 5 {
		t.Fatalf("expected 5 alerts, got %d (%+v)", len(got.Items), got.Items)
	}
	// Verify critical -> warning -> info ordering.
	if got.Items[0].ID != "payable_overdue" || got.Items[0].Severity != "critical" {
		t.Fatalf("first item = %+v, want payable_overdue critical", got.Items[0])
	}
	if got.Items[4].ID != "receivable_due_soon" || got.Items[4].Severity != "info" {
		t.Fatalf("last item = %+v, want receivable_due_soon info", got.Items[4])
	}
	assertCleanAlertCopy(t, got)
}

func TestBuildAlertsCashflowDistress(t *testing.T) {
	loc := period.Location("Asia/Jakarta")
	now := time.Date(2026, time.December, 11, 10, 0, 0, 0, loc)
	cycle := period.CurrentCycle(loc, now, 1) // 31 days, 11 elapsed, 20 remaining
	last := now
	prefs := alertPrefs{DailyReminderEnabled: false, DailyReminderHour: 20, BillReminderDays: 3, CashflowAlertEnabled: true}

	t.Run("deficit_burn_deficit_and_spike", func(t *testing.T) {
		accounts := []AccountDTO{{Balance: 500_000}}
		current := SummaryDTO{Income: 1_000_000, Expense: 2_200_000, Net: -1_200_000}
		prev := SummaryDTO{Income: 2_000_000, Expense: 1_500_000, Net: 500_000}

		got := buildAlerts(cycle, 1, prefs, accounts, current, prev, nil, nil, 1, &last, now, loc)
		if got.Cashflow.Status != "critical" || got.CriticalCount != 2 || got.WarningCount != 1 {
			t.Fatalf("counts/status = (status %q, crit %d, warn %d), want critical/2/1", got.Cashflow.Status, got.CriticalCount, got.WarningCount)
		}
		if got.Items[0].ID != "cashflow_deficit" || got.Items[1].ID != "cashflow_burn_deficit" || got.Items[2].ID != "cashflow_expense_spike" {
			t.Fatalf("unexpected cashflow items order: %+v", got.Items)
		}
		assertCleanAlertCopy(t, got)
	})

	t.Run("tight_burn_rate_and_small_expense_ignored", func(t *testing.T) {
		accounts := []AccountDTO{{Balance: 2_200_000}}
		current := SummaryDTO{Income: 5_000_000, Expense: 1_100_000, Net: 3_900_000}
		// 50,000 delta is >= 25% of 40,000? Wait: prev 80,000 -> 150,000 delta is 70,000 (< 100,000) so spike stays silent.
		prev := SummaryDTO{Income: 5_000_000, Expense: 1_050_000}
		got := buildAlerts(cycle, 1, prefs, accounts, current, prev, nil, nil, 1, &last, now, loc)
		if got.Cashflow.Status != "warning" || len(got.Items) != 1 || got.Items[0].ID != "cashflow_burn_tight" {
			t.Fatalf("got status=%q items=%+v, want warning / cashflow_burn_tight", got.Cashflow.Status, got.Items)
		}

		// Tiny expense jump below Rp100,000 does not trigger expense spike alert.
		safeAccounts := []AccountDTO{{Balance: 20_000_000}}
		gotTiny := buildAlerts(cycle, 1, prefs, safeAccounts, SummaryDTO{Income: 2_000_000, Expense: 100_000, Net: 1_900_000}, SummaryDTO{Expense: 50_000}, nil, nil, 1, &last, now, loc)
		if gotTiny.Cashflow.Status != "healthy" || len(gotTiny.Items) != 0 {
			t.Fatalf("tiny jump should stay healthy, got %+v", gotTiny.Items)
		}
	})

	t.Run("disabled_cashflow_alerts_suppresses_all", func(t *testing.T) {
		off := prefs
		off.CashflowAlertEnabled = false
		accounts := []AccountDTO{{Balance: 100_000}}
		current := SummaryDTO{Income: 1_000_000, Expense: 3_000_000, Net: -2_000_000}
		prev := SummaryDTO{Expense: 500_000}

		got := buildAlerts(cycle, 1, off, accounts, current, prev, nil, nil, 1, &last, now, loc)
		if got.Cashflow.Enabled || got.Cashflow.Status != "healthy" || len(got.Items) != 0 {
			t.Fatalf("disabled cashflow alerts should stay empty/healthy, got %+v items=%+v", got.Cashflow, got.Items)
		}
	})
}

func assertCleanAlertCopy(t *testing.T, dto AlertsSummaryDTO) {
	t.Helper()
	if dto.Items == nil {
		t.Fatal("items must be non-nil")
	}
	for _, item := range dto.Items {
		for _, text := range []string{item.Title, item.Message, item.ActionLabel} {
			if strings.Contains(text, "\u2014") || strings.Contains(text, "--") {
				t.Errorf("alert %s text contains forbidden dash: %q", item.ID, text)
			}
		}
	}
}
