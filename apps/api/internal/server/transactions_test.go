package server_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestUpdateTransactionChangesAccountAndBalances(t *testing.T) {
	e := newEnv(t)
	user := e.newUser()
	accountA := e.defaultAccount(user)
	accountBResponse := e.call(user, http.MethodPost, "/api/v1/accounts", map[string]any{
		"name": "Tabungan", "type": "bank", "openingBalance": 200000,
	}, "")
	if accountBResponse.Status != http.StatusCreated {
		t.Fatalf("create account B = %d: %s", accountBResponse.Status, accountBResponse.Raw)
	}
	accountB := dataOf(accountBResponse)["id"].(string)

	beforeA := e.balance(user, accountA)
	beforeB := e.balance(user, accountB)
	created := e.createExpense(user, accountA, "Belanja", 25000, uuid.NewString())
	if created.Status != http.StatusCreated {
		t.Fatalf("create expense = %d: %s", created.Status, created.Raw)
	}
	txID := dataOf(created)["transaction"].(map[string]any)["id"].(string)

	updated := e.call(user, http.MethodPatch, "/api/v1/transactions/"+txID, map[string]any{
		"version": 1, "accountId": accountB,
	}, "")
	if updated.Status != http.StatusOK {
		t.Fatalf("change account = %d: %s", updated.Status, updated.Raw)
	}
	if got := dataOf(updated)["accountId"]; got != accountB {
		t.Fatalf("accountId = %v, want %s", got, accountB)
	}
	if got := e.balance(user, accountA); got != beforeA {
		t.Fatalf("account A balance = %v, want %v", got, beforeA)
	}
	if got := e.balance(user, accountB); got != beforeB-25000 {
		t.Fatalf("account B balance = %v, want %v", got, beforeB-25000)
	}
}

func TestUpdateTransactionRejectsInvalidAccounts(t *testing.T) {
	t.Run("another user's account", func(t *testing.T) {
		e := newEnv(t)
		user := e.newUser()
		other := e.newUser()
		tx := e.createExpense(user, e.defaultAccount(user), "Belanja", 10000, uuid.NewString())
		if tx.Status != http.StatusCreated {
			t.Fatalf("create expense = %d: %s", tx.Status, tx.Raw)
		}
		txID := dataOf(tx)["transaction"].(map[string]any)["id"].(string)

		updated := e.call(user, http.MethodPatch, "/api/v1/transactions/"+txID, map[string]any{
			"version": 1, "accountId": e.defaultAccount(other),
		}, "")
		if updated.Status != http.StatusNotFound {
			t.Fatalf("change to another user's account = %d, want 404: %s", updated.Status, updated.Raw)
		}
	})

	t.Run("archived account", func(t *testing.T) {
		e := newEnv(t)
		user := e.newUser()
		tx := e.createExpense(user, e.defaultAccount(user), "Belanja", 10000, uuid.NewString())
		if tx.Status != http.StatusCreated {
			t.Fatalf("create expense = %d: %s", tx.Status, tx.Raw)
		}
		txID := dataOf(tx)["transaction"].(map[string]any)["id"].(string)
		archived := e.call(user, http.MethodPost, "/api/v1/accounts", map[string]any{
			"name": "Arsip", "type": "cash",
		}, "")
		if archived.Status != http.StatusCreated {
			t.Fatalf("create account to archive = %d: %s", archived.Status, archived.Raw)
		}
		accountID := dataOf(archived)["id"].(string)
		result := e.call(user, http.MethodDelete, "/api/v1/accounts/"+accountID, nil, "")
		if result.Status != http.StatusOK {
			t.Fatalf("archive account = %d: %s", result.Status, result.Raw)
		}

		updated := e.call(user, http.MethodPatch, "/api/v1/transactions/"+txID, map[string]any{
			"version": 1, "accountId": accountID,
		}, "")
		if updated.Status != http.StatusNotFound {
			t.Fatalf("change to archived account = %d, want 404: %s", updated.Status, updated.Raw)
		}
	})

	t.Run("transfer account is immutable here", func(t *testing.T) {
		e := newEnv(t)
		user := e.newUser()
		from := e.defaultAccount(user)
		toResponse := e.call(user, http.MethodPost, "/api/v1/accounts", map[string]any{
			"name": "Bank", "type": "bank",
		}, "")
		if toResponse.Status != http.StatusCreated {
			t.Fatalf("create transfer destination = %d: %s", toResponse.Status, toResponse.Raw)
		}
		to := dataOf(toResponse)["id"].(string)
		created := e.call(user, http.MethodPost, "/api/v1/transactions", map[string]any{
			"type": "transfer", "amount": 10000, "description": "Pindah", "fromAccountId": from, "toAccountId": to,
		}, uuid.NewString())
		if created.Status != http.StatusCreated {
			t.Fatalf("create transfer = %d: %s", created.Status, created.Raw)
		}
		txID := dataOf(created)["transaction"].(map[string]any)["id"].(string)

		updated := e.call(user, http.MethodPatch, "/api/v1/transactions/"+txID, map[string]any{
			"version": 1, "accountId": from,
		}, "")
		if updated.Status != http.StatusUnprocessableEntity {
			t.Fatalf("change transfer account = %d, want 422: %s", updated.Status, updated.Raw)
		}
	})
}

func TestUpdateTransactionChangesCategory(t *testing.T) {
	e := newEnv(t)
	user := e.newUser()
	other := e.newUser()
	expenseCategory := createTestCategory(t, e, user, "Makan", "expense")
	otherExpenseCategory := createTestCategory(t, e, user, "Transportasi", "expense")
	incomeCategory := createTestCategory(t, e, user, "Gaji", "income")
	foreignCategory := createTestCategory(t, e, other, "Belanja", "expense")

	created := e.call(user, http.MethodPost, "/api/v1/transactions", map[string]any{
		"type": "expense", "amount": 10000, "description": "Makan", "accountId": e.defaultAccount(user),
		"categoryId": expenseCategory, "source": "manual",
	}, uuid.NewString())
	if created.Status != http.StatusCreated {
		t.Fatalf("create expense = %d: %s", created.Status, created.Raw)
	}
	txID := dataOf(created)["transaction"].(map[string]any)["id"].(string)

	updated := e.call(user, http.MethodPatch, "/api/v1/transactions/"+txID, map[string]any{
		"version": 1, "categoryId": otherExpenseCategory,
	}, "")
	if updated.Status != http.StatusOK {
		t.Fatalf("change category = %d: %s", updated.Status, updated.Raw)
	}
	if got := dataOf(updated)["categoryId"]; got != otherExpenseCategory {
		t.Fatalf("categoryId = %v, want %s", got, otherExpenseCategory)
	}

	wrongKind := e.call(user, http.MethodPatch, "/api/v1/transactions/"+txID, map[string]any{
		"version": 2, "categoryId": incomeCategory,
	}, "")
	if wrongKind.Status != http.StatusUnprocessableEntity {
		t.Fatalf("change to different-kind category = %d, want 422: %s", wrongKind.Status, wrongKind.Raw)
	}

	foreign := e.call(user, http.MethodPatch, "/api/v1/transactions/"+txID, map[string]any{
		"version": 2, "categoryId": foreignCategory,
	}, "")
	if foreign.Status != http.StatusNotFound {
		t.Fatalf("change to another user's category = %d, want 404: %s", foreign.Status, foreign.Raw)
	}
}

func createTestCategory(t *testing.T, e *testEnv, token, name, kind string) string {
	t.Helper()
	result := e.call(token, http.MethodPost, "/api/v1/categories", map[string]any{
		"name": name + " " + uuid.NewString(), "kind": kind,
	}, "")
	if result.Status != http.StatusCreated {
		t.Fatalf("create %s category = %d: %s", kind, result.Status, result.Raw)
	}
	return dataOf(result)["id"].(string)
}
