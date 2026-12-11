package server_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestFinancialHealthUsesLedgerTransfersAndPayableInvoices(t *testing.T) {
	env := newEnv(t)
	token := env.newUser()
	cashID := env.defaultAccount(token)

	// Set payday cycle to day 16 and create a bank account with opening balance.
	meResp := env.call(token, http.MethodPatch, "/api/v1/me", map[string]any{
		"paydayDay": 16,
	}, "")
	if meResp.Status != http.StatusOK {
		t.Fatalf("patch paydayDay: %d (%s)", meResp.Status, meResp.Raw)
	}

	bankResp := env.call(token, http.MethodPost, "/api/v1/accounts", map[string]any{
		"name": "Mandiri", "type": "bank", "openingBalance": 12000000,
	}, "")
	if bankResp.Status != http.StatusCreated {
		t.Fatalf("create bank: %d (%s)", bankResp.Status, bankResp.Raw)
	}
	bankID := dataOf(bankResp)["id"].(string)

	// Record income, expense, and an internal transfer (which must not count as income/expense).
	incomeResp := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type": "income", "amount": 10000000, "description": "Gaji bulanan",
		"accountId": bankID, "source": "manual",
	}, uuid.NewString())
	if incomeResp.Status != http.StatusCreated {
		t.Fatalf("create income: %d (%s)", incomeResp.Status, incomeResp.Raw)
	}

	expenseResp := env.createExpense(token, bankID, "Belanja rutin", 2000000, uuid.NewString())
	if expenseResp.Status != http.StatusCreated {
		t.Fatalf("create expense: %d (%s)", expenseResp.Status, expenseResp.Raw)
	}

	transferResp := env.call(token, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type": "transfer", "amount": 1000000, "description": "Tarik tunai ATM",
		"fromAccountId": bankID, "toAccountId": cashID, "source": "manual",
	}, uuid.NewString())
	if transferResp.Status != http.StatusCreated {
		t.Fatalf("create transfer: %d (%s)", transferResp.Status, transferResp.Raw)
	}

	// Create one unpaid payable and one unpaid receivable; only payable enters debt ratio.
	payableResp := env.call(token, http.MethodPost, "/api/v1/invoices", map[string]any{
		"direction": "payable", "counterparty": "Bank Cicilan",
		"description": "Cicilan motor", "amount": 2500000,
		"dueDate": futureDeadline(5),
	}, "")
	if payableResp.Status != http.StatusCreated {
		t.Fatalf("create payable: %d (%s)", payableResp.Status, payableResp.Raw)
	}

	receivableResp := env.call(token, http.MethodPost, "/api/v1/invoices", map[string]any{
		"direction": "receivable", "counterparty": "Klien Web",
		"description": "Tagihan proyek", "amount": 4000000,
		"dueDate": futureDeadline(7),
	}, "")
	if receivableResp.Status != http.StatusCreated {
		t.Fatalf("create receivable: %d (%s)", receivableResp.Status, receivableResp.Raw)
	}

	healthResp := env.call(token, http.MethodGet, "/api/v1/analytics/financial-health", nil, "")
	if healthResp.Status != http.StatusOK {
		t.Fatalf("GET /analytics/financial-health: %d (%s)", healthResp.Status, healthResp.Raw)
	}
	data := dataOf(healthResp)

	if int(data["paydayDay"].(float64)) != 16 {
		t.Fatalf("paydayDay = %v, want 16", data["paydayDay"])
	}

	ef := data["emergencyFund"].(map[string]any)
	// Liquid balance = 12,000,000 + 10,000,000 - 2,000,000 = 20,000,000 (transfer preserves total).
	if int64(ef["liquidBalance"].(float64)) != 20000000 {
		t.Fatalf("liquidBalance = %v, want 20000000", ef["liquidBalance"])
	}

	dr := data["debtRatio"].(map[string]any)
	if int64(dr["totalUnpaidPayables"].(float64)) != 2500000 {
		t.Fatalf("totalUnpaidPayables = %v, want 2500000", dr["totalUnpaidPayables"])
	}
	if int(dr["unpaidPayableCount"].(float64)) != 1 {
		t.Fatalf("unpaidPayableCount = %v, want 1", dr["unpaidPayableCount"])
	}
	if int64(dr["averageMonthlyIncome"].(float64)) != 10000000 {
		t.Fatalf("averageMonthlyIncome = %v, want 10000000", dr["averageMonthlyIncome"])
	}
	if dr["debtToIncomeRatio"].(float64) != 0.25 || dr["status"] != "healthy" {
		t.Fatalf("debtRatio = (%v, %v), want (0.25, healthy)", dr["debtToIncomeRatio"], dr["status"])
	}

	sr := data["savingsRate"].(map[string]any)
	if int64(sr["periodIncome"].(float64)) != 10000000 || int64(sr["periodExpense"].(float64)) != 2000000 {
		t.Fatalf("savingsRate income/expense = (%v, %v), want (10000000, 2000000)", sr["periodIncome"], sr["periodExpense"])
	}
	if sr["rate"].(float64) != 0.8 || sr["status"] != "healthy" {
		t.Fatalf("savingsRate rate/status = (%v, %v), want (0.8, healthy)", sr["rate"], sr["status"])
	}

	assumptions := data["assumptions"].([]any)
	limitations := data["limitations"].([]any)
	if len(assumptions) == 0 || len(limitations) == 0 {
		t.Fatalf("assumptions=%d limitations=%d, want non-empty", len(assumptions), len(limitations))
	}
}
