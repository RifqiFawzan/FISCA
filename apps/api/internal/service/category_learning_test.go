package service

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
)

// ---------------------------------------------------------------------------
// pure matching logic
// ---------------------------------------------------------------------------

func TestSuggestLearnedCategory(t *testing.T) {
	food := "cat-food"
	drink := "cat-drink"
	transport := "cat-transport"
	salary := "cat-salary"

	learned := []learnedCategory{
		{Description: "Kopi susu gula aren", Type: "expense", CategoryID: food, CategoryName: "Makanan"},
		{Description: "Teh manis", Type: "expense", CategoryID: drink, CategoryName: "Minuman"},
		{Description: "Pertamax full tank", Type: "expense", CategoryID: transport, CategoryName: "Transportasi"},
		{Description: "Gaji bulanan", Type: "income", CategoryID: salary, CategoryName: "Gaji"},
	}

	tests := []struct {
		name        string
		kind        string
		description string
		wantID      string
	}{
		{name: "exact match", kind: "expense", description: "Kopi susu gula aren", wantID: food},
		{name: "strongly similar subset", kind: "expense", description: "Kopi susu", wantID: food},
		{name: "strongly similar superset", kind: "expense", description: "Kopi susu gula aren karamel", wantID: food},
		{name: "income kind only matches income", kind: "income", description: "Gaji bulanan", wantID: salary},
		{name: "wrong kind is ignored", kind: "expense", description: "Gaji bulanan", wantID: ""},
		{name: "no overlap", kind: "expense", description: "Bayar listrik", wantID: ""},
		{name: "empty description", kind: "expense", description: "", wantID: ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := suggestLearnedCategory(learned, test.kind, test.description)
			if test.wantID == "" {
				if got != nil {
					t.Fatalf("suggestion = %+v, want nil", got)
				}
				return
			}
			if got == nil || got.CategoryID != test.wantID {
				t.Fatalf("suggestion = %+v, want category %q", got, test.wantID)
			}
		})
	}
}

func TestSuggestLearnedCategoryAmbiguityIsIgnored(t *testing.T) {
	learned := []learnedCategory{
		{Description: "Kopi susu", Type: "expense", CategoryID: "food", CategoryName: "Makanan"},
		{Description: "Kopi hitam", Type: "expense", CategoryID: "drink", CategoryName: "Minuman"},
	}
	// "Kopi" is a subset of both learned descriptions but points at two
	// different categories, so nothing should be suggested.
	if got := suggestLearnedCategory(learned, "expense", "Kopi"); got != nil {
		t.Fatalf("ambiguous match = %+v, want nil", got)
	}
	// An exact match to one entry still wins over the ambiguity.
	if got := suggestLearnedCategory(learned, "expense", "Kopi susu"); got == nil || got.CategoryID != "food" {
		t.Fatalf("exact match = %+v, want food", got)
	}
}

// ---------------------------------------------------------------------------
// integration with audit logs + assistant flow
// ---------------------------------------------------------------------------

func mustCreateCategory(t *testing.T, svc *Service, ctx context.Context, userID uuid.UUID, name, kind string) CategoryDTO {
	t.Helper()
	existing, err := svc.ListCategories(ctx, svc.Q, userID, kind)
	if err != nil {
		t.Fatalf("list categories %q: %v", name, err)
	}
	for _, category := range existing {
		if strings.EqualFold(category.Name, name) {
			return category
		}
	}
	category, err := svc.CreateCategory(ctx, svc.Q, userID, CreateCategoryInput{Name: name, Kind: kind})
	if err != nil {
		t.Fatalf("create category %q: %v", name, err)
	}
	return category
}

func recordUserCategoryCorrection(t *testing.T, svc *Service, ctx context.Context, userID uuid.UUID, description, fromID, toID string, actor string) {
	t.Helper()
	tx, _, err := svc.CreateTransaction(ctx, svc.Q, userID, CreateTransactionInput{
		Type:        "expense",
		Amount:      50000,
		Description: description,
		Source:      "chat",
		CategoryID:  &fromID,
	}, WriteContext{Actor: actor})
	if err != nil {
		t.Fatalf("create transaction: %v", err)
	}
	if _, err := svc.UpdateTransaction(ctx, svc.Q, userID, tx.ID, UpdateTransactionInput{
		Version:    1,
		CategoryID: &toID,
	}, WriteContext{Actor: actor}); err != nil {
		t.Fatalf("update category: %v", err)
	}
}

func hasLearnedCategoryWarning(warnings []Warning, categoryName string) bool {
	for _, warning := range warnings {
		if warning.Type == "LEARNED_CATEGORY" && strings.Contains(warning.Message, categoryName) {
			return true
		}
	}
	return false
}

func TestAssistantLearnsCategoryFromUserCorrection(t *testing.T) {
	svc, userID, ctx := newAssistantRegressionEnv(t)
	from := mustCreateCategory(t, svc, ctx, userID, "Belanja", "expense")
	to := mustCreateCategory(t, svc, ctx, userID, "Bensin", "expense")
	recordUserCategoryCorrection(t, svc, ctx, userID, "Pertamax full tank", from.ID, to.ID, "user")

	stubAssistantToolCalls(t, svc,
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{makeToolCall("tc_1", "create_transaction", map[string]any{
				"type":        "expense",
				"amount":      50000,
				"description": "Pertamax full tank",
			})}
		},
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{makeToolCall("tc_2", "finish", map[string]any{
				"resultIds": []string{"res_1"},
			})}
		},
	)
	out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "catat pertamax full tank 50rb"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if out.Card.Transaction == nil {
		t.Fatalf("transaction card missing: %+v", out.Card)
	}
	if out.Card.Transaction.CategoryID == nil || *out.Card.Transaction.CategoryID != to.ID {
		t.Fatalf("category = %v, want %q", out.Card.Transaction.CategoryID, to.ID)
	}
	if !hasLearnedCategoryWarning(out.Card.Warnings, to.Name) {
		t.Fatalf("warnings = %+v, want learned category warning mentioning %q", out.Card.Warnings, to.Name)
	}
}

func TestAssistantLearnsCategoryStronglySimilarDescription(t *testing.T) {
	svc, userID, ctx := newAssistantRegressionEnv(t)
	from := mustCreateCategory(t, svc, ctx, userID, "Lainnya", "expense")
	to := mustCreateCategory(t, svc, ctx, userID, "Ngopi Bareng", "expense")
	recordUserCategoryCorrection(t, svc, ctx, userID, "Kopi susu gula aren", from.ID, to.ID, "user")

	stubAssistantToolCalls(t, svc,
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{makeToolCall("tc_1", "create_transaction", map[string]any{
				"type":        "expense",
				"amount":      18000,
				"description": "Kopi susu",
			})}
		},
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{makeToolCall("tc_2", "finish", map[string]any{
				"resultIds": []string{"res_1"},
			})}
		},
	)
	out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "beli kopi susu 18rb"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if out.Card.Transaction == nil {
		t.Fatalf("transaction card missing: %+v", out.Card)
	}
	if out.Card.Transaction.CategoryID == nil || *out.Card.Transaction.CategoryID != to.ID {
		t.Fatalf("category = %v, want %q", out.Card.Transaction.CategoryID, to.ID)
	}
	if !hasLearnedCategoryWarning(out.Card.Warnings, to.Name) {
		t.Fatalf("warnings = %+v, want learned category warning mentioning %q", out.Card.Warnings, to.Name)
	}
}

func TestAssistantDoesNotLearnFromAIActor(t *testing.T) {
	svc, userID, ctx := newAssistantRegressionEnv(t)
	from := mustCreateCategory(t, svc, ctx, userID, "Belanja", "expense")
	to := mustCreateCategory(t, svc, ctx, userID, "Bensin", "expense")
	recordUserCategoryCorrection(t, svc, ctx, userID, "Pertamax full tank", from.ID, to.ID, "ai")

	stubAssistantToolCalls(t, svc,
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{makeToolCall("tc_1", "create_transaction", map[string]any{
				"type":        "expense",
				"amount":      50000,
				"description": "Pertamax full tank",
			})}
		},
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{makeToolCall("tc_2", "finish", map[string]any{
				"resultIds": []string{"res_1"},
			})}
		},
	)
	out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "catat pertamax full tank 50rb"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if out.Card.Transaction == nil {
		t.Fatalf("transaction card missing: %+v", out.Card)
	}
	if out.Card.Transaction.CategoryID != nil {
		t.Fatalf("category = %v, want nil (AI actor must not be learned)", out.Card.Transaction.CategoryID)
	}
	if hasLearnedCategoryWarning(out.Card.Warnings, to.Name) {
		t.Fatalf("warnings = %+v, want no learned category warning", out.Card.Warnings)
	}
}

func TestAssistantDoesNotOverrideExplicitAICategory(t *testing.T) {
	svc, userID, ctx := newAssistantRegressionEnv(t)
	from := mustCreateCategory(t, svc, ctx, userID, "Belanja", "expense")
	to := mustCreateCategory(t, svc, ctx, userID, "Bensin", "expense")
	recordUserCategoryCorrection(t, svc, ctx, userID, "Pertamax full tank", from.ID, to.ID, "user")

	categories, err := svc.ListCategories(ctx, svc.Q, userID, "expense")
	if err != nil {
		t.Fatalf("list categories: %v", err)
	}
	var transportasi string
	for _, category := range categories {
		if category.Name == "Transportasi" {
			transportasi = category.ID
			break
		}
	}
	if transportasi == "" {
		t.Fatal("default Transportasi category missing")
	}

	stubAssistantToolCalls(t, svc,
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{makeToolCall("tc_1", "create_transaction", map[string]any{
				"type":        "expense",
				"amount":      50000,
				"description": "Pertamax full tank",
				"category":    "Transportasi",
			})}
		},
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{makeToolCall("tc_2", "finish", map[string]any{
				"resultIds": []string{"res_1"},
			})}
		},
	)
	out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "catat pertamax full tank 50rb"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if out.Card.Transaction == nil {
		t.Fatalf("transaction card missing: %+v", out.Card)
	}
	if out.Card.Transaction.CategoryID == nil || *out.Card.Transaction.CategoryID != transportasi {
		t.Fatalf("category = %v, want %q (explicit AI category)", out.Card.Transaction.CategoryID, transportasi)
	}
	if hasLearnedCategoryWarning(out.Card.Warnings, to.Name) {
		t.Fatalf("warnings = %+v, want no learned category warning", out.Card.Warnings)
	}
}

func TestAssistantLearnsCategoryForMultiTransaction(t *testing.T) {
	svc, userID, ctx := newAssistantRegressionEnv(t)
	from := mustCreateCategory(t, svc, ctx, userID, "Lainnya", "expense")
	to := mustCreateCategory(t, svc, ctx, userID, "Ngopi Bareng", "expense")
	recordUserCategoryCorrection(t, svc, ctx, userID, "Kopi susu gula aren", from.ID, to.ID, "user")

	stubAssistantToolCalls(t, svc,
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{
				makeToolCall("tc_1", "create_transaction", map[string]any{
					"type":        "expense",
					"amount":      15000,
					"description": "Roti",
				}),
				makeToolCall("tc_2", "create_transaction", map[string]any{
					"type":        "expense",
					"amount":      20000,
					"description": "Kopi susu",
				}),
			}
		},
		func(_ *testing.T, _ map[string]any) []ai.ToolCall {
			return []ai.ToolCall{makeToolCall("tc_3", "finish", map[string]any{
				"resultIds": []string{"res_1", "res_2"},
			})}
		},
	)
	out, err := svc.HandleMessage(ctx, svc.Q, userID, AssistantRequest{Text: "beli roti 15rb dan kopi susu 20rb"}, WriteContext{})
	if err != nil {
		t.Fatalf("handle message: %v", err)
	}
	if len(out.Card.Items) != 2 {
		t.Fatalf("card items = %d, want 2", len(out.Card.Items))
	}
	kopi := out.Card.Items[1]
	if kopi.CategoryID == nil || *kopi.CategoryID != to.ID {
		t.Fatalf("kopi category = %v, want %q", kopi.CategoryID, to.ID)
	}
	if !hasLearnedCategoryWarning(out.Card.Warnings, to.Name) {
		t.Fatalf("warnings = %+v, want learned category warning mentioning %q", out.Card.Warnings, to.Name)
	}
}
