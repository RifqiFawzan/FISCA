package server_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestInvoiceLifecycleAndLedgerSettlement(t *testing.T) {
	env := newEnv(t)
	token := env.newUser()
	cashID := env.defaultAccount(token)

	// Opening balance on a bank pot to verify payable/receivable ledger flow.
	bank := env.call(token, http.MethodPost, "/api/v1/accounts", map[string]any{
		"name": "BCA", "type": "bank", "openingBalance": 1000000,
	}, "")
	if bank.Status != http.StatusCreated {
		t.Fatalf("create bank: %d (%s)", bank.Status, bank.Raw)
	}
	bankID := dataOf(bank)["id"].(string)

	payable := env.call(token, http.MethodPost, "/api/v1/invoices", map[string]any{
		"direction":     "payable",
		"invoiceNumber": "TAG-001",
		"counterparty":  "PLN",
		"description":   "Tagihan listrik",
		"amount":        250000,
		"dueDate":       futureDeadline(-2), // overdue
	}, "")
	if payable.Status != http.StatusCreated {
		t.Fatalf("create payable: %d (%s)", payable.Status, payable.Raw)
	}
	payableID := dataOf(payable)["id"].(string)
	if got := dataOf(payable)["isOverdue"].(bool); !got {
		t.Fatal("past dueDate unpaid invoice must report isOverdue=true")
	}

	receivable := env.call(token, http.MethodPost, "/api/v1/invoices", map[string]any{
		"direction":    "receivable",
		"counterparty": "PT Maju",
		"description":  "Desain web",
		"amount":       1500000,
		"dueDate":      futureDeadline(35),
	}, "")
	if receivable.Status != http.StatusCreated {
		t.Fatalf("create receivable: %d (%s)", receivable.Status, receivable.Raw)
	}
	receivableID := dataOf(receivable)["id"].(string)

	// Unpaid invoices must NOT modify account balances.
	accountsBefore := env.call(token, http.MethodGet, "/api/v1/accounts", nil, "")
	for _, item := range accountsBefore.Body["data"].([]any) {
		acc := item.(map[string]any)
		if acc["id"].(string) == bankID && acc["balance"].(float64) != 1000000 {
			t.Fatalf("unpaid invoice changed balance: %v", acc["balance"])
		}
	}

	// Optimistic locking on PATCH.
	stale := env.call(token, http.MethodPatch, "/api/v1/invoices/"+payableID, map[string]any{
		"version": 99, "amount": 300000,
	}, "")
	if stale.Status != http.StatusConflict {
		t.Fatalf("stale patch status = %d, want 409", stale.Status)
	}

	// Pay the payable invoice -> creates expense transaction and reduces bank balance.
	idem := uuid.NewString()
	paid := env.call(token, http.MethodPost, "/api/v1/invoices/"+payableID+"/pay", map[string]any{
		"version": 1, "accountId": bankID,
	}, idem)
	if paid.Status != http.StatusOK {
		t.Fatalf("pay payable: %d (%s)", paid.Status, paid.Raw)
	}
	if paidData := dataOf(paid); paidData["invoice"].(map[string]any)["status"] != "paid" {
		t.Fatalf("expected status paid, got %v", paidData["invoice"])
	}
	// Idempotent replay returns same result without double-deducting.
	replay := env.call(token, http.MethodPost, "/api/v1/invoices/"+payableID+"/pay", map[string]any{
		"version": 1, "accountId": bankID,
	}, idem)
	if replay.Status != http.StatusOK {
		t.Fatalf("pay replay: %d (%s)", replay.Status, replay.Raw)
	}

	// Pay receivable into cash account.
	paidRec := env.call(token, http.MethodPost, "/api/v1/invoices/"+receivableID+"/pay", map[string]any{
		"version": 1, "accountId": cashID,
	}, uuid.NewString())
	if paidRec.Status != http.StatusOK {
		t.Fatalf("pay receivable: %d (%s)", paidRec.Status, paidRec.Raw)
	}

	accountsAfter := env.call(token, http.MethodGet, "/api/v1/accounts", nil, "")
	for _, item := range accountsAfter.Body["data"].([]any) {
		acc := item.(map[string]any)
		if acc["id"].(string) == bankID && acc["balance"].(float64) != 750000 {
			t.Fatalf("BCA balance = %v, want 750000", acc["balance"])
		}
		if acc["id"].(string) == cashID && acc["balance"].(float64) != 1500000 {
			t.Fatalf("Cash balance = %v, want 1500000", acc["balance"])
		}
	}
}

func TestInvoiceCrossUserIsolation(t *testing.T) {
	env := newEnv(t)
	owner := env.newUser()
	stranger := env.newUser()

	created := env.call(owner, http.MethodPost, "/api/v1/invoices", map[string]any{
		"direction":    "payable",
		"counterparty": "Vendor Rahasia",
		"description":  "Sewa",
		"amount":       500000,
		"dueDate":      futureDeadline(5),
	}, "")
	id := dataOf(created)["id"].(string)

	if r := env.call(stranger, http.MethodGet, "/api/v1/invoices/"+id, nil, ""); r.Status != http.StatusNotFound {
		t.Fatalf("stranger get = %d, want 404", r.Status)
	}
	if r := env.call(stranger, http.MethodPost, "/api/v1/invoices/"+id+"/pay", map[string]any{}, uuid.NewString()); r.Status != http.StatusNotFound {
		t.Fatalf("stranger pay = %d, want 404", r.Status)
	}
}

func TestAssistantAnswersAllSupportedQuestions(t *testing.T) {
	env := newEnv(t)
	token := env.newUser()
	cashID := env.defaultAccount(token)

	// Categories to test comparison and budget exceedance.
	cats := env.call(token, http.MethodGet, "/api/v1/categories?kind=expense", nil, "")
	var foodID, transportID string
	for _, raw := range cats.Body["data"].([]any) {
		c := raw.(map[string]any)
		switch c["name"].(string) {
		case "Makanan & Minuman":
			foodID = c["id"].(string)
		case "Transportasi":
			transportID = c["id"].(string)
		}
	}

	now := time.Now().UTC()
	lastMonth := time.Date(now.Year(), now.Month(), 15, 10, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	thisMonth := time.Date(now.Year(), now.Month(), 2, 10, 0, 0, 0, time.UTC)
	nextMonthDue := time.Date(now.Year(), now.Month(), 10, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0).Format("2006-01-02")

	// Seed previous month and current month expenses + income.
	seedTx := func(txType, catID string, amount int64, desc string, when time.Time) {
		body := map[string]any{
			"type": txType, "amount": amount, "description": desc,
			"accountId": cashID, "occurredAt": when.Format(time.RFC3339), "source": "manual",
		}
		if catID != "" {
			body["categoryId"] = catID
		}
		res := env.call(token, http.MethodPost, "/api/v1/transactions", body, uuid.NewString())
		if res.Status != http.StatusCreated {
			t.Fatalf("seed tx %s: %d (%s)", desc, res.Status, res.Raw)
		}
	}
	seedTx("income", "", 5000000, "Gaji bulan lalu", lastMonth)
	seedTx("expense", foodID, 200000, "Makan bulan lalu", lastMonth)
	seedTx("expense", foodID, 600000, "Makan bulan ini", thisMonth)
	seedTx("expense", transportID, 150000, "Ojek bulan ini", thisMonth)

	// Budget allocating only food at 400k (exceeded) leaving Transportasi unbudgeted.
	b := env.call(token, http.MethodPost, "/api/v1/budgets", map[string]any{
		"period":       "this_month",
		"overallLimit": 1000000,
		"allocations": []map[string]any{
			{"categoryId": foodID, "limitAmount": 400000},
		},
	}, "")
	if b.Status != http.StatusCreated {
		t.Fatalf("create budget: %d (%s)", b.Status, b.Raw)
	}

	// Unpaid invoice due next month.
	inv := env.call(token, http.MethodPost, "/api/v1/invoices", map[string]any{
		"direction":    "payable",
		"counterparty": "Internet",
		"description":  "Tagihan wifi",
		"amount":       300000,
		"dueDate":      nextMonthDue,
	}, "")
	if inv.Status != http.StatusCreated {
		t.Fatalf("create invoice: %d (%s)", inv.Status, inv.Raw)
	}

	ask := func(q string) map[string]any {
		res := env.call(token, http.MethodPost, "/api/v1/assistant/messages", map[string]any{
			"text": q, "source": "text",
		}, "")
		if res.Status != http.StatusOK {
			t.Fatalf("ask %q: %d (%s)", q, res.Status, res.Raw)
		}
		return dataOf(res)
	}

	// Q1: spending comparison
	r1 := ask("Mengapa pengeluaran bulan ini meningkat?")
	if r1["card"].(map[string]any)["type"] != "spending_comparison" {
		t.Fatalf("q1 card = %v", r1["card"])
	}
	if !strings.Contains(r1["reply"].(string), "Makanan & Minuman") {
		t.Fatalf("q1 reply missing driver category: %s", r1["reply"])
	}

	// Q2: unpaid invoices
	r2 := ask("Invoice mana yang belum dibayar?")
	if r2["card"].(map[string]any)["type"] != "invoice_list" {
		t.Fatalf("q2 card = %v", r2["card"])
	}
	if !strings.Contains(r2["reply"].(string), "Internet") {
		t.Fatalf("q2 reply missing invoice counterparty: %s", r2["reply"])
	}

	// Q3: bank mutation unsupported
	r3 := ask("Transaksi mana yang belum cocok dengan mutasi bank?")
	if r3["card"].(map[string]any)["type"] != "recommendation" {
		t.Fatalf("q3 card = %v", r3["card"])
	}

	// Q4: next month cash flow forecast
	r4 := ask("Berapa estimasi cash flow bulan depan?")
	if r4["card"].(map[string]any)["type"] != "cash_flow_forecast" {
		t.Fatalf("q4 card = %v", r4["card"])
	}
	forecast := r4["card"].(map[string]any)["forecast"].(map[string]any)
	if forecast["scheduledPayables"].(float64) != 300000 {
		t.Fatalf("q4 scheduledPayables = %v, want 300000", forecast["scheduledPayables"])
	}

	// Q5: off-budget expenses
	r5 := ask("Pengeluaran mana yang tidak sesuai anggaran?")
	if r5["card"].(map[string]any)["type"] != "budget_status" {
		t.Fatalf("q5 card = %v", r5["card"])
	}
	reply5 := r5["reply"].(string)
	if !strings.Contains(reply5, "Makanan & Minuman") || !strings.Contains(reply5, "Transportasi") {
		t.Fatalf("q5 reply should mention exceeded and unbudgeted categories: %s", reply5)
	}
}
