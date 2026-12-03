package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
)

func TestSelectBudgetProposalCategory(t *testing.T) {
	categories := []CategoryDTO{
		{ID: "food", Name: "Makanan", Kind: "expense"},
		{ID: "transport", Name: "Transportasi", Kind: "expense"},
		{ID: "salary", Name: "Gaji", Kind: "income"},
	}

	tests := []struct {
		name        string
		category    string
		text        string
		wantID      string
		wantMention bool
		wantFound   bool
	}{
		{
			name:        "category from intent",
			category:    "tRaNsPoRtAsI",
			wantID:      "transport",
			wantMention: true,
			wantFound:   true,
		},
		{
			name:        "category from text prefix",
			text:        "naikkan budget makan jadi 2jt",
			wantID:      "food",
			wantMention: true,
			wantFound:   true,
		},
		{
			name:        "unknown text category",
			text:        "naikkan anggaran liburan jadi 2jt",
			wantMention: true,
			wantFound:   false,
		},
		{
			name:      "overall budget",
			text:      "ubah budget jadi 4jt",
			wantFound: false,
		},
		{
			name:        "income category is not eligible",
			category:    "Gaji",
			wantMention: true,
			wantFound:   false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			category, _, mentioned, found := selectBudgetProposalCategory(categories, test.category, test.text)
			if mentioned != test.wantMention || found != test.wantFound {
				t.Fatalf("mentioned/found = %v/%v, want %v/%v", mentioned, found, test.wantMention, test.wantFound)
			}
			if test.wantFound && category.ID != test.wantID {
				t.Errorf("category ID = %q, want %q", category.ID, test.wantID)
			}
		})
	}
}

func TestHasUngroundedRupiah(t *testing.T) {
	tests := []struct {
		name    string
		answer  string
		context string
		want    bool
	}{
		{
			name:    "number in financial context",
			answer:  "Pengeluaran tercatat Rp1.250.000.",
			context: "Pengeluaran Rp1.250.000.",
		},
		{
			name:    "spaced rupiah matches",
			answer:  "Tersisa Rp 250.000.",
			context: "Sisa Rp250.000.",
		},
		{
			name:    "negative amount in financial context",
			answer:  "Net tercatat Rp-1.250.000.",
			context: "Net Rp-1.250.000.",
		},
		{
			name:    "unlisted number",
			answer:  "Pengeluaran tercatat Rp999.999.999.",
			context: "Pengeluaran Rp1.250.000.",
			want:    true,
		},
		{
			name:    "decimal amount is ignored",
			answer:  "Nilainya Rp1.250.000,50.",
			context: "Tidak ada nominal terformat.",
		},
		{
			name:    "answer without rupiah amount",
			answer:  "Pengeluaran tampak meningkat.",
			context: "Pengeluaran Rp1.250.000.",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := hasUngroundedRupiah(test.answer, test.context); got != test.want {
				t.Errorf("hasUngroundedRupiah() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestAssistantCategoryBudgetProposalPreservesOverallAndOtherAllocations(t *testing.T) {
	svc, userID, ctx := newAssistantRegressionEnv(t)
	makanan, err := svc.CreateCategory(ctx, svc.Q, userID, CreateCategoryInput{Name: "Makanan", Kind: "expense"})
	if err != nil {
		t.Fatalf("create Makanan category: %v", err)
	}
	transportasi, err := svc.CreateCategory(ctx, svc.Q, userID, CreateCategoryInput{Name: "Uji Lain", Kind: "expense"})
	if err != nil {
		t.Fatalf("create other category: %v", err)
	}
	budget, err := svc.CreateBudget(ctx, svc.Q, userID, CreateBudgetInput{
		Period:       "this_month",
		OverallLimit: 5_000_000,
		Allocations: []AllocationInput{
			{CategoryID: makanan.ID, LimitAmount: 1_000_000},
			{CategoryID: transportasi.ID, LimitAmount: 500_000},
		},
	}, WriteContext{})
	if err != nil {
		t.Fatalf("create budget: %v", err)
	}
	stubAssistantAI(t, svc, `{"kind":"proposal","amount":2000000,"categoryName":"Makanan","confidence":0.99}`)

	out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "naikkan budget makan jadi 2jt"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if out.Card.Proposal == nil {
		t.Fatalf("proposal card missing: %+v", out.Card)
	}
	var changes BudgetChanges
	if err := json.Unmarshal(out.Card.Proposal.Changes, &changes); err != nil {
		t.Fatalf("decode proposal changes: %v", err)
	}
	if changes.OverallLimit != nil {
		t.Fatalf("proposal changed overall limit: %d", *changes.OverallLimit)
	}
	if changes.Allocations == nil {
		t.Fatal("proposal allocations are nil")
	}
	limits := make(map[string]int64)
	for _, allocation := range *changes.Allocations {
		limits[allocation.CategoryID] = allocation.LimitAmount
	}
	if len(limits) != 2 || limits[makanan.ID] != 2_000_000 || limits[transportasi.ID] != 500_000 {
		t.Errorf("proposal allocations = %+v, want Makanan 2000000 and Uji Lain 500000", limits)
	}
	if budget.OverallLimit != 5_000_000 {
		t.Fatalf("fixture overall limit = %d, want 5000000", budget.OverallLimit)
	}

	stubAssistantAI(t, svc, `{"kind":"proposal","amount":5000000,"categoryName":"Makanan","confidence":0.99}`)
	overLimit, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "naikkan budget makan jadi 5jt"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle over-limit message: %v", err)
	}
	if overLimit.Card.Type != "clarification" || !strings.Contains(overLimit.Reply, "Rp5.000.000") {
		t.Fatalf("over-limit response = %+v, want clarification mentioning the total limit", overLimit)
	}
	proposals, err := svc.ListProposals(ctx, svc.Q, userID, "pending", 20)
	if err != nil {
		t.Fatalf("list proposals: %v", err)
	}
	if len(proposals) != 1 {
		t.Fatalf("pending proposals = %d, want only the original proposal", len(proposals))
	}
}

func TestAssistantRejectsPayableCreateTransactionType(t *testing.T) {
	svc, userID, ctx := newAssistantRegressionEnv(t)
	stubAssistantAI(t, svc, `{"kind":"create_transaction","type":"payable","amount":50000,"description":"Tagihan listrik","confidence":0.99}`)

	out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "catat tagihan listrik 50rb"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if out.Card.Type != "clarification" {
		t.Fatalf("card type = %q, want clarification", out.Card.Type)
	}
	page, err := svc.ListTransactions(ctx, svc.Q, userID, ListTransactionsInput{Limit: 10})
	if err != nil {
		t.Fatalf("list transactions: %v", err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("transactions recorded = %d, want none", len(page.Items))
	}
}

func TestAssistantRejectsInvoiceTypeInMultiTransaction(t *testing.T) {
	svc, userID, ctx := newAssistantRegressionEnv(t)
	stubAssistantAI(t, svc, `{"kind":"create_transaction","type":"expense","amount":70000,"confidence":0.99,"items":[{"type":"expense","amount":20000,"description":"Kopi"},{"type":"payable","amount":50000,"description":"Tagihan listrik"}]}`)

	out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "beli kopi 20rb dan catat tagihan listrik 50rb"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if out.Card.Type != "clarification" {
		t.Fatalf("card type = %q, want clarification", out.Card.Type)
	}
	page, err := svc.ListTransactions(ctx, svc.Q, userID, ListTransactionsInput{Limit: 10})
	if err != nil {
		t.Fatalf("list transactions: %v", err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("transactions recorded = %d, want none", len(page.Items))
	}
}

func TestAssistantRejectsUngroundedConsultationAmount(t *testing.T) {
	svc, userID, ctx := newAssistantRegressionEnv(t)
	stubAssistantAI(t, svc, `{"kind":"consultation","answer":"Pengeluaranmu bulan ini mencapai Rp999.999.999.","withCard":false,"confidence":0.99}`)

	out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "bagaimana pengeluaranku?"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if out.Reply != "Aku tidak bisa memastikan angka itu dari data backend. Coba minta ringkasan periode tertentu." {
		t.Fatalf("reply = %q, want deterministic grounding response", out.Reply)
	}
	if out.Card.Type != "recommendation" {
		t.Fatalf("card type = %q, want recommendation", out.Card.Type)
	}
}

func newAssistantRegressionEnv(t *testing.T) (*Service, uuid.UUID, context.Context) {
	t.Helper()
	svc, pool := newResetEnv(t)
	svc.Cfg.AITimeout = 5 * time.Second
	ctx := context.Background()
	userID := uuid.New()
	if _, err := svc.EnsureUser(ctx, svc.Q, userID, fmt.Sprintf("assistant-regression-%s@example.test", userID), "Uji Assistant"); err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})
	return svc, userID, ctx
}

func stubAssistantAI(t *testing.T, svc *Service, intent string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		response := map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]string{"content": intent}},
			},
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	svc.AI = ai.New("test-key", server.URL, "", "test-model", "", "", 5*time.Second)
	svc.AI.HTTP = server.Client()
}
