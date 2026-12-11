package server_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestAlertsAndReminderPreferencesLifecycle(t *testing.T) {
	env := newEnv(t)
	token := env.newUser()
	accountID := env.defaultAccount(token)

	// Invalid reminder preferences must fail validation (422).
	badHour := env.call(token, http.MethodPatch, "/api/v1/me", map[string]any{
		"dailyReminderHour": 24,
	}, "")
	if badHour.Status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid hour status = %d, want 422", badHour.Status)
	}

	badWindow := env.call(token, http.MethodPatch, "/api/v1/me", map[string]any{
		"billReminderDays": 0,
	}, "")
	if badWindow.Status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid billReminderDays status = %d, want 422", badWindow.Status)
	}

	// Valid preference update persists across GET /me.
	updatedMe := env.call(token, http.MethodPatch, "/api/v1/me", map[string]any{
		"dailyReminderEnabled": true,
		"dailyReminderHour":    19,
		"billReminderDays":     5,
		"cashflowAlertEnabled": true,
	}, "")
	if updatedMe.Status != http.StatusOK {
		t.Fatalf("patch /me: %d (%s)", updatedMe.Status, updatedMe.Raw)
	}
	meData := dataOf(updatedMe)
	if int(meData["dailyReminderHour"].(float64)) != 19 || int(meData["billReminderDays"].(float64)) != 5 {
		t.Fatalf("unexpected persisted reminder prefs: %+v", meData)
	}

	// Create income + larger expense today -> loggedToday=true and cashflow deficit.
	inc := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type": "income", "amount": 1000000, "description": "Uang masuk",
		"accountId": accountID, "source": "manual",
	}, uuid.NewString())
	if inc.Status != http.StatusCreated {
		t.Fatalf("create income: %d (%s)", inc.Status, inc.Raw)
	}
	exp := env.createExpense(token, accountID, "Belanja besar", 1500000, uuid.NewString())
	if exp.Status != http.StatusCreated {
		t.Fatalf("create expense: %d (%s)", exp.Status, exp.Raw)
	}

	// Create overdue payable, due-soon receivable, and due subscription.
	payResp := env.call(token, http.MethodPost, "/api/v1/invoices", map[string]any{
		"direction": "payable", "counterparty": "PLN",
		"description": "Listrik", "amount": 300000,
		"dueDate": futureDeadline(-2),
	}, "")
	if payResp.Status != http.StatusCreated {
		t.Fatalf("create payable: %d (%s)", payResp.Status, payResp.Raw)
	}

	recResp := env.call(token, http.MethodPost, "/api/v1/invoices", map[string]any{
		"direction": "receivable", "counterparty": "Klien",
		"description": "Desain", "amount": 900000,
		"dueDate": futureDeadline(2),
	}, "")
	if recResp.Status != http.StatusCreated {
		t.Fatalf("create receivable: %d (%s)", recResp.Status, recResp.Raw)
	}

	subResp := env.call(token, http.MethodPost, "/api/v1/subscriptions", map[string]any{
		"name": "Hosting", "amount": 150000,
		"dueDate": futureDeadline(1), "cycle": "monthly", "notes": "Bulanan",
	}, "")
	if subResp.Status != http.StatusCreated {
		t.Fatalf("create subscription: %d (%s)", subResp.Status, subResp.Raw)
	}

	alertsResp := env.call(token, http.MethodGet, "/api/v1/analytics/alerts", nil, "")
	if alertsResp.Status != http.StatusOK {
		t.Fatalf("GET /analytics/alerts: %d (%s)", alertsResp.Status, alertsResp.Raw)
	}
	data := dataOf(alertsResp)

	daily := data["dailyLogging"].(map[string]any)
	if daily["loggedToday"] != true || daily["shouldRemind"] != false {
		t.Fatalf("dailyLogging = %+v, want loggedToday=true, shouldRemind=false", daily)
	}

	debt := data["debtSummary"].(map[string]any)
	if int(debt["overduePayableCount"].(float64)) != 1 ||
		int(debt["dueSoonReceivableCount"].(float64)) != 1 ||
		int(debt["dueSubscriptionCount"].(float64)) != 1 {
		t.Fatalf("unexpected debtSummary: %+v", debt)
	}

	cf := data["cashflow"].(map[string]any)
	if cf["enabled"] != true || cf["status"] != "critical" {
		t.Fatalf("cashflow = %+v, want enabled=true, status=critical", cf)
	}

	seen := map[string]string{}
	for _, rawItem := range data["items"].([]any) {
		item := rawItem.(map[string]any)
		seen[item["id"].(string)] = item["severity"].(string)
	}
	if seen["payable_overdue"] != "critical" {
		t.Errorf("payable_overdue severity = %q, want critical", seen["payable_overdue"])
	}
	if seen["receivable_due_soon"] != "info" {
		t.Errorf("receivable_due_soon severity = %q, want info", seen["receivable_due_soon"])
	}
	if seen["subscription_due"] == "" {
		t.Error("expected subscription_due alert")
	}
	if seen["cashflow_deficit"] != "critical" {
		t.Errorf("cashflow_deficit severity = %q, want critical", seen["cashflow_deficit"])
	}

	// Disabling cashflowAlertEnabled suppresses cashflow alerts.
	disableCf := env.call(token, http.MethodPatch, "/api/v1/me", map[string]any{
		"cashflowAlertEnabled": false,
	}, "")
	if disableCf.Status != http.StatusOK {
		t.Fatalf("disable cashflow alert: %d (%s)", disableCf.Status, disableCf.Raw)
	}

	afterDisable := dataOf(env.call(token, http.MethodGet, "/api/v1/analytics/alerts", nil, ""))
	if cfAfter := afterDisable["cashflow"].(map[string]any); cfAfter["enabled"] != false || cfAfter["status"] != "healthy" {
		t.Fatalf("cashflow after disable = %+v, want enabled=false, status=healthy", cfAfter)
	}
	for _, rawItem := range afterDisable["items"].([]any) {
		item := rawItem.(map[string]any)
		if item["category"] == "cashflow" {
			t.Fatalf("unexpected cashflow alert when disabled: %+v", item)
		}
	}
}
