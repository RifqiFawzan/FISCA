package server_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestUpdateAccountLifecycle(t *testing.T) {
	env := newEnv(t)
	token := env.newUser()
	other := env.newUser()

	bcaResp := env.call(token, http.MethodPost, "/api/v1/accounts", map[string]any{
		"name": "BCA", "type": "bank", "openingBalance": 1_000_000, "isDefault": true,
	}, "")
	if bcaResp.Status != http.StatusCreated {
		t.Fatalf("create BCA = %d: %s", bcaResp.Status, bcaResp.Raw)
	}
	bcaID := dataOf(bcaResp)["id"].(string)

	gopayResp := env.call(token, http.MethodPost, "/api/v1/accounts", map[string]any{
		"name": "GoPay", "type": "ewallet", "openingBalance": 200_000,
	}, "")
	if gopayResp.Status != http.StatusCreated {
		t.Fatalf("create GoPay = %d: %s", gopayResp.Status, gopayResp.Raw)
	}

	// Expense 250.000 -> ledger-derived balance for BCA becomes 750.000.
	expResp := env.createExpense(token, bcaID, "Belanja bulanan", 250_000, uuid.NewString())
	if expResp.Status != http.StatusCreated {
		t.Fatalf("create expense = %d: %s", expResp.Status, expResp.Raw)
	}

	// Rename, change type, and adjust openingBalance (1.000.000 -> 1.050.000) so balance becomes 800.000.
	updated := env.call(token, http.MethodPatch, "/api/v1/accounts/"+bcaID, map[string]any{
		"name":           "BCA Utama",
		"type":           "other",
		"openingBalance": 1_050_000,
	}, "")
	if updated.Status != http.StatusOK {
		t.Fatalf("patch account = %d: %s", updated.Status, updated.Raw)
	}
	updData := dataOf(updated)
	if updData["name"] != "BCA Utama" || updData["type"] != "other" {
		t.Fatalf("unexpected updated name/type: %+v", updData)
	}
	if got := int64(updData["openingBalance"].(float64)); got != 1_050_000 {
		t.Fatalf("openingBalance = %d, want 1050000", got)
	}
	if got := int64(updData["balance"].(float64)); got != 800_000 {
		t.Fatalf("derived balance = %d, want 800000", got)
	}

	// Verify GET /accounts preserves derived balance and updated fields.
	if got := int64(env.balance(token, bcaID)); got != 800_000 {
		t.Fatalf("GET /accounts balance = %d, want 800000", got)
	}

	// Verify audit trail entry was recorded for the account update.
	var auditCount int
	if err := env.pool.QueryRow(
		context.Background(),
		`SELECT COUNT(*) FROM audit_logs WHERE entity_type = 'account' AND entity_id = $1 AND action = 'update'`,
		bcaID,
	).Scan(&auditCount); err != nil {
		t.Fatalf("query audit_logs: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("audit_logs count = %d, want 1", auditCount)
	}

	// Negative openingBalance is allowed for reconciliation (-50.000 opening - 250.000 expense = -300.000).
	negUpdated := env.call(token, http.MethodPatch, "/api/v1/accounts/"+bcaID, map[string]any{
		"openingBalance": -50_000,
	}, "")
	if negUpdated.Status != http.StatusOK {
		t.Fatalf("negative openingBalance = %d: %s", negUpdated.Status, negUpdated.Raw)
	}
	if got := int64(dataOf(negUpdated)["balance"].(float64)); got != -300_000 {
		t.Fatalf("negative derived balance = %d, want -300000", got)
	}

	// POST /accounts/{id}/default should also return the ledger-derived balance, not raw openingBalance.
	setDef := env.call(token, http.MethodPost, "/api/v1/accounts/"+bcaID+"/default", nil, "")
	if setDef.Status != http.StatusOK {
		t.Fatalf("set default = %d: %s", setDef.Status, setDef.Raw)
	}
	if got := int64(dataOf(setDef)["balance"].(float64)); got != -300_000 {
		t.Fatalf("setDefault balance = %d, want -300000", got)
	}

	t.Run("validation, conflict, archive, and isolation rules", func(t *testing.T) {
		blankName := env.call(token, http.MethodPatch, "/api/v1/accounts/"+bcaID, map[string]any{
			"name": "   ",
		}, "")
		if blankName.Status != http.StatusUnprocessableEntity {
			t.Errorf("blank name status = %d, want 422 (%s)", blankName.Status, blankName.Raw)
		}

		badType := env.call(token, http.MethodPatch, "/api/v1/accounts/"+bcaID, map[string]any{
			"type": "crypto",
		}, "")
		if badType.Status != http.StatusUnprocessableEntity {
			t.Errorf("invalid type status = %d, want 422 (%s)", badType.Status, badType.Raw)
		}

		tooBig := env.call(token, http.MethodPatch, "/api/v1/accounts/"+bcaID, map[string]any{
			"openingBalance": int64(2_000_000_000_000),
		}, "")
		if tooBig.Status != http.StatusUnprocessableEntity {
			t.Errorf("out-of-range openingBalance status = %d, want 422 (%s)", tooBig.Status, tooBig.Raw)
		}

		dupName := env.call(token, http.MethodPatch, "/api/v1/accounts/"+bcaID, map[string]any{
			"name": "GoPay",
		}, "")
		if dupName.Status != http.StatusConflict {
			t.Errorf("duplicate name status = %d, want 409 (%s)", dupName.Status, dupName.Raw)
		}

		crossUser := env.call(other, http.MethodPatch, "/api/v1/accounts/"+bcaID, map[string]any{
			"name": "Hijack",
		}, "")
		if crossUser.Status != http.StatusNotFound {
			t.Errorf("cross-user patch status = %d, want 404 (%s)", crossUser.Status, crossUser.Raw)
		}

		arch := env.call(token, http.MethodDelete, "/api/v1/accounts/"+bcaID, nil, "")
		if arch.Status != http.StatusOK {
			t.Fatalf("archive account = %d: %s", arch.Status, arch.Raw)
		}
		afterArchive := env.call(token, http.MethodPatch, "/api/v1/accounts/"+bcaID, map[string]any{
			"name": "Setelah arsip",
		}, "")
		if afterArchive.Status != http.StatusNotFound {
			t.Errorf("patch archived account status = %d, want 404 (%s)", afterArchive.Status, afterArchive.Raw)
		}
	})
}
