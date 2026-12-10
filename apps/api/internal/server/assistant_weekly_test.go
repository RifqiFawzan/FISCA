package server_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestAssistantSuggestsWeeklySpendFromRemainingBudget(t *testing.T) {
	e := newEnv(t)
	user := e.newUser()
	budget := e.call(user, http.MethodPost, "/api/v1/budgets", map[string]any{
		"period": "this_month", "overallLimit": 1000000,
	}, "")
	if budget.Status != http.StatusCreated {
		t.Fatalf("create budget = %d: %s", budget.Status, budget.Raw)
	}
	dashboard := e.call(user, http.MethodGet, "/api/v1/analytics/dashboard?period=this_month", nil, "")
	if dashboard.Status != http.StatusOK {
		t.Fatalf("dashboard = %d: %s", dashboard.Status, dashboard.Raw)
	}
	weeklyPlan, ok := dataOf(dashboard)["weeklySpendingPlan"].(map[string]any)
	if !ok || weeklyPlan["suggestedTotal"].(float64) <= 0 {
		t.Fatalf("dashboard should include a calculated weekly plan: %s", dashboard.Raw)
	}

	reply := e.call(user, http.MethodPost, "/api/v1/assistant/messages", map[string]any{
		"text": "beri saya saran pengeluaran untuk 7 hari ke depan",
	}, "")
	if reply.Status != http.StatusOK {
		t.Fatalf("weekly advice = %d: %s", reply.Status, reply.Raw)
	}
	data := dataOf(reply)
	card := data["card"].(map[string]any)
	if card["type"] != "recommendation" || card["amount"].(float64) <= 0 {
		t.Fatalf("card should carry a calculated recommendation amount: %s", reply.Raw)
	}
	body := card["body"].(string)
	if !strings.Contains(body, "pagu belanja") || strings.Contains(body, "tidak bisa memastikan angka") {
		t.Fatalf("unexpected advice: %s", body)
	}
}

func TestAssistantWeeklySpendAsksForBudgetBeforeGivingCap(t *testing.T) {
	e := newEnv(t)
	user := e.newUser()

	reply := e.call(user, http.MethodPost, "/api/v1/assistant/messages", map[string]any{
		"text": "beri saya saran pengeluaran untuk 7 hari ke depan",
	}, "")
	if reply.Status != http.StatusOK {
		t.Fatalf("weekly advice = %d: %s", reply.Status, reply.Raw)
	}
	data := dataOf(reply)
	card := data["card"].(map[string]any)
	if card["type"] != "recommendation" || card["amount"] != nil {
		t.Fatalf("without budget, advice must not claim a spending cap: %s", reply.Raw)
	}
	if !strings.Contains(data["reply"].(string), "Belum ada budget aktif") {
		t.Fatalf("reply should explain missing budget: %s", reply.Raw)
	}
}
