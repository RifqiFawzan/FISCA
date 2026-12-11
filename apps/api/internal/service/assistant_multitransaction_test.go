package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
)

func TestAssistantCreatesAIItemsAndClarifiesBareDescriptions(t *testing.T) {
	tests := []struct {
		name         string
		text         string
		steps        []scriptedOpenAIStep
		wantTypes    []string
		wantAmounts  []int64
		wantCategory string
		wantClarify  bool
	}{
		{
			name: "income and expense",
			text: "gaji 5jt dan beli kopi 20rb",
			steps: []scriptedOpenAIStep{
				func(_ *testing.T, _ map[string]any) []ai.ToolCall {
					return []ai.ToolCall{
						makeToolCall("tc_1", "create_transaction", map[string]any{
							"type":        "income",
							"amount":      5000000,
							"description": "Gaji",
							"category":    "Gaji",
						}),
						makeToolCall("tc_2", "create_transaction", map[string]any{
							"type":        "expense",
							"amount":      20000,
							"description": "Kopi",
							"category":    "Makanan & Minuman",
						}),
					}
				},
				func(_ *testing.T, _ map[string]any) []ai.ToolCall {
					return []ai.ToolCall{makeToolCall("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1", "res_2"},
						"note":      "Keduanya sudah dicatat.",
					})}
				},
			},
			wantTypes:   []string{"income", "expense"},
			wantAmounts: []int64{5_000_000, 20_000},
		},
		{
			name: "AI categories",
			text: "beli roti 15rb dan kopi 20rb",
			steps: []scriptedOpenAIStep{
				func(_ *testing.T, _ map[string]any) []ai.ToolCall {
					return []ai.ToolCall{
						makeToolCall("tc_1", "create_transaction", map[string]any{
							"type":        "expense",
							"amount":      15000,
							"description": "Roti",
							"category":    "Makanan & Minuman",
						}),
						makeToolCall("tc_2", "create_transaction", map[string]any{
							"type":        "expense",
							"amount":      20000,
							"description": "Kopi",
							"category":    "Makanan & Minuman",
						}),
					}
				},
				func(_ *testing.T, _ map[string]any) []ai.ToolCall {
					return []ai.ToolCall{makeToolCall("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1", "res_2"},
						"note":      "Keduanya sudah dicatat.",
					})}
				},
			},
			wantTypes:    []string{"expense", "expense"},
			wantAmounts:  []int64{15_000, 20_000},
			wantCategory: "Makanan & Minuman",
		},
		{
			name: "bare descriptions",
			text: "bayar 50rb dan beli 20rb",
			steps: []scriptedOpenAIStep{
				func(_ *testing.T, _ map[string]any) []ai.ToolCall {
					return []ai.ToolCall{
						makeToolCall("tc_1", "create_transaction", map[string]any{
							"type":        "expense",
							"amount":      50000,
							"description": "Bayar",
						}),
						makeToolCall("tc_2", "create_transaction", map[string]any{
							"type":        "expense",
							"amount":      20000,
							"description": "Beli",
						}),
					}
				},
				func(t *testing.T, body map[string]any) []ai.ToolCall {
					toolMsg := lastOpenAIToolMessage(body)
					if !strings.Contains(toolMsg, `"done":false`) || !strings.Contains(toolMsg, "Deskripsi terlalu umum") {
						t.Fatalf("expected generic description block, got %s", toolMsg)
					}
					return []ai.ToolCall{makeToolCall("tc_3", "finish", map[string]any{
						"resultIds": []string{},
						"askUser":   "Sebutkan objek transaksi yang dimaksud, misalnya bayar listrik 50rb.",
					})}
				},
			},
			wantClarify: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			svc, pool := newResetEnv(t)
			svc.Cfg.AITimeout = 5 * time.Second
			stubAssistantToolCalls(t, svc, test.steps...)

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
