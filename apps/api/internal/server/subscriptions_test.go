package server_test

import (
	"net/http"
	"testing"
)

func TestSubscriptionLifecycleAndIsolation(t *testing.T) {
	env := newEnv(t)
	owner, other := env.newUser(), env.newUser()
	input := map[string]any{"name": "AI Pro", "amount": 100000, "dueDate": "2027-01-31", "cycle": "monthly", "notes": ""}
	created := env.call(owner, http.MethodPost, "/api/v1/subscriptions", input, "")
	if created.Status != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Status, created.Raw)
	}
	id := dataOf(created)["id"].(string)
	listed := env.call(owner, http.MethodGet, "/api/v1/subscriptions", nil, "")
	if listed.Status != http.StatusOK || len(listed.Body["data"].([]any)) != 1 {
		t.Fatalf("list: %s", listed.Raw)
	}
	foreign := env.call(other, http.MethodGet, "/api/v1/subscriptions", nil, "")
	if foreign.Status != http.StatusOK || len(foreign.Body["data"].([]any)) != 0 {
		t.Fatalf("isolation: %s", foreign.Raw)
	}
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		response := env.call(other, method, "/api/v1/subscriptions/"+id, input, "")
		if response.Status != http.StatusNotFound {
			t.Fatalf("foreign %s: %d %s", method, response.Status, response.Raw)
		}
	}
	input["dueDate"] = "2027-02-28"
	updated := env.call(owner, http.MethodPatch, "/api/v1/subscriptions/"+id, input, "")
	if updated.Status != http.StatusOK || dataOf(updated)["dueDate"] != "2027-02-28" {
		t.Fatalf("update: %s", updated.Raw)
	}
	deleted := env.call(owner, http.MethodDelete, "/api/v1/subscriptions/"+id, nil, "")
	if deleted.Status != http.StatusOK {
		t.Fatalf("delete: %s", deleted.Raw)
	}
}
