package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
)

func TestAssistantCreatesAIItemsAndClarifiesBareDescriptions(t *testing.T) {
	tests := []struct {
		name         string
		text         string
		intent       string
		wantTypes    []string
		wantAmounts  []int64
		wantCategory string
		wantClarify  bool
	}{
		{
			name: "income and expense",
			text: "gaji 5jt dan beli kopi 20rb",
			intent: `{"kind":"create_transaction","type":"expense","amount":5020000,"confidence":0.99,"items":[` +
				`{"type":"income","amount":5000000,"description":"Gaji","categoryName":"Gaji"},` +
				`{"type":"expense","amount":20000,"description":"Kopi","categoryName":"Makanan & Minuman"}]}`,
			wantTypes:   []string{"income", "expense"},
			wantAmounts: []int64{5_000_000, 20_000},
		},
		{
			name: "AI categories",
			text: "beli roti 15rb dan kopi 20rb",
			intent: `{"kind":"create_transaction","type":"expense","amount":35000,"confidence":0.99,"items":[` +
				`{"type":"expense","amount":15000,"description":"Roti","categoryName":"Makanan & Minuman"},` +
				`{"type":"expense","amount":20000,"description":"Kopi","categoryName":"Makanan & Minuman"}]}`,
			wantTypes:    []string{"expense", "expense"},
			wantAmounts:  []int64{15_000, 20_000},
			wantCategory: "Makanan & Minuman",
		},
		{
			name: "bare descriptions",
			text: "bayar 50rb dan beli 20rb",
			intent: `{"kind":"create_transaction","type":"expense","amount":70000,"confidence":0.99,"items":[` +
				`{"type":"expense","amount":50000,"description":"Bayar"},` +
				`{"type":"expense","amount":20000,"description":"Beli"}]}`,
			wantClarify: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			svc, pool := newResetEnv(t)
			svc.Cfg.AITimeout = 5 * time.Second
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				response := map[string]any{
					"choices": []any{
						map[string]any{"message": map[string]string{"content": test.intent}},
					},
				}
				_ = json.NewEncoder(w).Encode(response)
			}))
			defer server.Close()
			svc.AI = ai.New("test-key", server.URL, "", "test-model", "", "", 5*time.Second)
			svc.AI.HTTP = server.Client()

			ctx := context.Background()
			userID := uuid.New()
			if _, err := svc.EnsureUser(ctx, svc.Q, userID, fmt.Sprintf("assistant-%s@example.test", userID), "Uji Assistant"); err != nil {
				t.Fatalf("ensure user: %v", err)
			}
			t.Cleanup(func() {
				_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
			})

			out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: test.text}, WriteContext{})
			if err != nil {
				t.Fatalf("handle message: %v", err)
			}
			if test.wantClarify {
				if out.Card.Type != "clarification" {
					t.Fatalf("card type = %q, want clarification", out.Card.Type)
				}
				page, err := svc.ListTransactions(ctx, svc.Q, userID, ListTransactionsInput{Limit: 10})
				if err != nil {
					t.Fatalf("list transactions: %v", err)
				}
				if len(page.Items) != 0 {
					t.Fatalf("transactions = %d, want none", len(page.Items))
				}
				return
			}

			if len(out.Card.Items) != len(test.wantTypes) {
				t.Fatalf("card items = %d, want %d", len(out.Card.Items), len(test.wantTypes))
			}
			for i, item := range out.Card.Items {
				if item.Type != test.wantTypes[i] || item.Amount != test.wantAmounts[i] {
					t.Errorf("item[%d] = %s/%d, want %s/%d", i, item.Type, item.Amount, test.wantTypes[i], test.wantAmounts[i])
				}
				if test.wantCategory != "" && (item.CategoryName == nil || *item.CategoryName != test.wantCategory) {
					t.Errorf("item[%d] category = %v, want %q", i, item.CategoryName, test.wantCategory)
				}
			}
		})
	}
}
