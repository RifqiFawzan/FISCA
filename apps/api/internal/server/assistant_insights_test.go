package server_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/period"
)

func TestAssistantInsightsAndPaydayCycle(t *testing.T) {
	env := newEnv(t)
	token := env.newUser()

	if res := env.call(token, http.MethodPatch, "/api/v1/me", map[string]any{
		"timezone":  "Asia/Jakarta",
		"paydayDay": 16,
	}, ""); res.Status != http.StatusOK {
		t.Fatalf("patch /me: %d (%s)", res.Status, res.Raw)
	}

	bankResp := env.call(token, http.MethodPost, "/api/v1/accounts", map[string]any{
		"name":           "Bank Uji Insight",
		"type":           "bank",
		"openingBalance": 5_000_000,
	}, "")
	if bankResp.Status != http.StatusCreated {
		t.Fatalf("create bank account: %d (%s)", bankResp.Status, bankResp.Raw)
	}
	bankID := dataOf(bankResp)["id"].(string)

	loc := period.Location("Asia/Jakarta")
	now := time.Now().In(loc)
	activeCycle := period.CurrentCycle(loc, now, 16)
	insideCycleAt := activeCycle.StartDate.In(loc).Add(time.Minute)
	outsideCycleAt := activeCycle.StartDate.In(loc).AddDate(0, 0, -2)

	createTx := func(txType string, amount int64, desc string, occurredAt time.Time) {
		t.Helper()
		res := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
			"type":        txType,
			"amount":      amount,
			"description": desc,
			"accountId":   bankID,
			"occurredAt":  occurredAt.UTC().Format(time.RFC3339),
			"source":      "manual",
		}, uuid.NewString())
		if res.Status != http.StatusCreated {
			t.Fatalf("create tx %s: %d (%s)", desc, res.Status, res.Raw)
		}
	}

	// Income inside cycle + expenses inside and outside the payday 16 window.
	createTx("income", 4_000_000, "Gaji siklus", insideCycleAt)
	createTx("expense", 300_000, "Belanja luar siklus", outsideCycleAt)
	createTx("expense", 450_000, "Belanja awal siklus", insideCycleAt)
	createTx("expense", 150_000, "Makan hari ini", now)

	invResp := env.call(token, http.MethodPost, "/api/v1/invoices", map[string]any{
		"direction":    "payable",
		"counterparty": "Listrik Gedung",
		"description":  "Tagihan jatuh tempo",
		"amount":       250_000,
		"dueDate":      futureDeadline(-1),
	}, "")
	if invResp.Status != http.StatusCreated {
		t.Fatalf("create invoice: %d (%s)", invResp.Status, invResp.Raw)
	}

	dashResp := env.call(token, http.MethodGet, "/api/v1/analytics/dashboard?period=this_month", nil, "")
	if dashResp.Status != http.StatusOK {
		t.Fatalf("dashboard: %d (%s)", dashResp.Status, dashResp.Raw)
	}
	dashData := dataOf(dashResp)
	dashBurn := dashData["burnRate"].(map[string]any)

	healthResp := env.call(token, http.MethodGet, "/api/v1/analytics/financial-health", nil, "")
	if healthResp.Status != http.StatusOK {
		t.Fatalf("financial-health: %d (%s)", healthResp.Status, healthResp.Raw)
	}
	healthData := dataOf(healthResp)

	alertsResp := env.call(token, http.MethodGet, "/api/v1/analytics/alerts", nil, "")
	if alertsResp.Status != http.StatusOK {
		t.Fatalf("alerts: %d (%s)", alertsResp.Status, alertsResp.Raw)
	}
	alertsData := dataOf(alertsResp)

	// 1. Assistant burn rate matches dashboard burnRate.
	burnChat := env.call(token, http.MethodPost, "/api/v1/assistant/messages", map[string]any{
		"text":   "berapa burn rate harian dan estimasi saldo akhir saya",
		"source": "text",
	}, "")
	if burnChat.Status != http.StatusOK {
		t.Fatalf("assistant burn rate: %d (%s)", burnChat.Status, burnChat.Raw)
	}
	burnCard := dataOf(burnChat)["card"].(map[string]any)
	if burnCard["type"] != "burn_rate" {
		t.Fatalf("burn card type = %v, want burn_rate", burnCard["type"])
	}
	cardBurn := burnCard["burnRate"].(map[string]any)
	if int64(cardBurn["dailyBurnRate"].(float64)) != int64(dashBurn["dailyBurnRate"].(float64)) ||
		int64(cardBurn["projectedEndBalance"].(float64)) != int64(dashBurn["projectedEndBalance"].(float64)) {
		t.Fatalf("assistant burnRate (%+v) disagrees with dashboard (%+v)", cardBurn, dashBurn)
	}

	// 2. Assistant financial health matches analytics/financial-health.
	healthChat := env.call(token, http.MethodPost, "/api/v1/assistant/messages", map[string]any{
		"text":   "cek kesehatan keuangan dan runway dana darurat saya",
		"source": "text",
	}, "")
	if healthChat.Status != http.StatusOK {
		t.Fatalf("assistant financial health: %d (%s)", healthChat.Status, healthChat.Raw)
	}
	healthCard := dataOf(healthChat)["card"].(map[string]any)
	if healthCard["type"] != "financial_health" {
		t.Fatalf("health card type = %v, want financial_health", healthCard["type"])
	}
	cardHealth := healthCard["financialHealth"].(map[string]any)
	if cardHealth["overallStatus"] != healthData["overallStatus"] {
		t.Fatalf("assistant overallStatus = %v, want %v", cardHealth["overallStatus"], healthData["overallStatus"])
	}

	// 3. Assistant alerts match analytics/alerts.
	alertsChat := env.call(token, http.MethodPost, "/api/v1/assistant/messages", map[string]any{
		"text":   "ada peringatan atau alert keuangan hari ini",
		"source": "text",
	}, "")
	if alertsChat.Status != http.StatusOK {
		t.Fatalf("assistant alerts: %d (%s)", alertsChat.Status, alertsChat.Raw)
	}
	alertsCard := dataOf(alertsChat)["card"].(map[string]any)
	if alertsCard["type"] != "alerts_summary" {
		t.Fatalf("alerts card type = %v, want alerts_summary", alertsCard["type"])
	}
	cardAlerts := alertsCard["alerts"].(map[string]any)
	if len(cardAlerts["items"].([]any)) != len(alertsData["items"].([]any)) ||
		int(cardAlerts["criticalCount"].(float64)) != int(alertsData["criticalCount"].(float64)) {
		t.Fatalf("assistant alerts (%+v) disagree with endpoint (%+v)", cardAlerts, alertsData)
	}

	// 4. "berapa pengeluaran siklus ini" uses payday 16 bounds (600.000, excludes 300.000 outside cycle).
	cycleChat := env.call(token, http.MethodPost, "/api/v1/assistant/messages", map[string]any{
		"text":   "berapa pengeluaran siklus ini?",
		"source": "text",
	}, "")
	if cycleChat.Status != http.StatusOK {
		t.Fatalf("assistant cycle spending: %d (%s)", cycleChat.Status, cycleChat.Raw)
	}
	cycleData := dataOf(cycleChat)
	cycleCard := cycleData["card"].(map[string]any)
	if cycleCard["type"] != "financial_summary" {
		t.Fatalf("cycle card type = %v, want financial_summary", cycleCard["type"])
	}
	cycleSum := cycleCard["summary"].(map[string]any)
	if gotExp := int64(cycleSum["expense"].(float64)); gotExp != 600_000 {
		t.Fatalf("cycle expense = %d, want 600000 (reply=%v)", gotExp, cycleData["reply"])
	}
	if reply, _ := cycleData["reply"].(string); !strings.Contains(reply, "600.000") {
		t.Errorf("cycle reply should include 600.000, got %q", reply)
	}
}
