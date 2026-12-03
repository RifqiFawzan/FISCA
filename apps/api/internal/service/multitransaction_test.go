package service

import (
	"testing"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
)

func TestSplitTransactionSegments(t *testing.T) {
	cases := []struct {
		text string
		want int
	}{
		{"beli makan 25 ribu dan kopi 18 ribu", 2},
		{"beli makan 25rb, kopi 18rb", 2},
		{"beli makan 25rb; kopi 18rb; teh 5rb", 3},
		{"beli makan 25rb terus kopi 18rb", 2},
		{"makan nasgor15rb + minum6rb", 2},
		{"makan nasgor15rb & minum6rb", 2},
		{"catat makan siang 25rb", 1},
		{"  ", 0},
	}
	for _, tc := range cases {
		got := splitTransactionSegments(tc.text)
		if len(got) != tc.want {
			t.Errorf("splitTransactionSegments(%q) = %d parts, want %d (%v)", tc.text, len(got), tc.want, got)
		}
	}
}

func TestParseMultiSegmentsHappyPath(t *testing.T) {
	parsed := parseMultiSegments(
		splitTransactionSegments("beli makan 25 ribu dan kopi 18 ribu"),
		"expense",
		"chat",
	)
	if len(parsed) != 2 {
		t.Fatalf("segments = %d, want 2", len(parsed))
	}
	if parsed[0].input.Amount != 25000 || parsed[1].input.Amount != 18000 {
		t.Fatalf("amounts = %d, %d; want 25000, 18000", parsed[0].input.Amount, parsed[1].input.Amount)
	}
	if parsed[0].input.Description != "Beli makan" {
		t.Errorf("first description = %q, want %q", parsed[0].input.Description, "Beli makan")
	}
	if parsed[1].input.Description != "Kopi" {
		t.Errorf("second description = %q, want %q", parsed[1].input.Description, "Kopi")
	}
	for _, segment := range parsed {
		if segment.input.Type != "expense" || segment.input.Source != "chat" {
			t.Errorf("input = %+v, want type=expense source=chat", segment.input)
		}
	}
}

// A part without its own amount must not be dropped: the sentence goes back to
// the single path so nothing is silently lost.
func TestParseMultiSegmentsRequiresEveryAmount(t *testing.T) {
	cases := []string{
		"beli makan 25rb dan kopi",              // second part has no amount
		"beli makan dan kopi 18rb",              // first part has no amount
		"beli makan 25rb dan kopi dan teh 18rb", // middle part has no amount
	}
	for _, text := range cases {
		if got := parseMultiSegments(splitTransactionSegments(text), "expense", "chat"); got != nil {
			t.Errorf("parseMultiSegments(%q) = %d segments, want nil", text, len(got))
		}
	}
}

func TestParseMultiSegmentsRejectsTooFew(t *testing.T) {
	if got := parseMultiSegments(splitTransactionSegments("catat makan siang 25rb"), "expense", "chat"); got != nil {
		t.Fatalf("single sentence must not enter the multi path, got %d segments", len(got))
	}
	if got := parseMultiSegments(nil, "expense", "chat"); got != nil {
		t.Fatal("empty input must return nil")
	}
}

// Default type and source are applied per segment.
func TestParseMultiSegmentsDefaults(t *testing.T) {
	parsed := parseMultiSegments(splitTransactionSegments("beli makan 25rb dan kopi 18rb"), "", "")
	if len(parsed) != 2 {
		t.Fatalf("segments = %d, want 2", len(parsed))
	}
	for _, segment := range parsed {
		if segment.input.Type != "expense" || segment.input.Source != "chat" {
			t.Errorf("defaults not applied: %+v", segment.input)
		}
	}
}

// A sentence with two amounts but no recognized separator must still yield
// the full total from the raw text: this is the value the single path
// reconciles against so no item is silently dropped (user report: makan
// nasgor15rb dan minum6rb recorded only15000 instead of21000).
func TestParseAmountFromTextSumsLooseItems(t *testing.T) {
	amount, ok := parseAmountFromText("makan nasgor15rb minum6rb")
	if !ok {
		t.Fatal("expected a parseable total")
	}
	if amount != 21000 {
		t.Errorf("total = %d, want 21000", amount)
	}
}

func TestMatchCategoryID(t *testing.T) {
	categories := []CategoryDTO{
		{ID: "cat-1", Name: "Transportasi", Kind: "expense"},
		{ID: "cat-2", Name: "Gaji", Kind: "income"},
	}
	if got := matchCategoryID(categories, "expense", "transportasi ke kantor 15rb"); got != "cat-1" {
		t.Errorf("match = %q, want cat-1", got)
	}
	if got := matchCategoryID(categories, "expense", "beli gula 12rb"); got != "" {
		t.Errorf("match = %q, want empty", got)
	}
	if got := matchCategoryID(categories, "income", "gaji bulanan 5jt"); got != "cat-2" {
		t.Errorf("match = %q, want cat-2", got)
	}
}

func TestCategoryNameNormalization(t *testing.T) {
	category := CategoryDTO{ID: "food", Name: "Makanan & Minuman", Kind: "expense"}
	if got, want := normalizeCategoryName(category.Name), "makanan dan minuman"; got != want {
		t.Errorf("normalizeCategoryName(%q) = %q, want %q", category.Name, got, want)
	}
	if normalizeCategoryName("Makanan") == normalizeCategoryName(category.Name) {
		t.Fatal("short and full category names must not normalize to the same value")
	}
	if _, matched, _ := matchCategoryByNormalizedName([]CategoryDTO{category}, "expense", "Makanan"); matched {
		t.Fatal("short category name must not match by normalization alone")
	}
	if got := matchCategoryID([]CategoryDTO{category}, "expense", "makanan dan minuman"); got != category.ID {
		t.Errorf("matchCategoryID = %q, want %q", got, category.ID)
	}
	if got, ok := matchBudgetProposalCategory([]CategoryDTO{category}, "Makanan dan Minuman"); !ok || got.ID != category.ID {
		t.Errorf("matchBudgetProposalCategory = (%+v, %v), want category %q", got, ok, category.ID)
	}
	segments := parseAIMultiSegments([]ai.Item{
		{Type: "expense", Amount: 18_000, Description: "Kopi", CategoryName: "Makanan dan Minuman"},
		{Type: "expense", Amount: 20_000, Description: "Roti"},
	}, []CategoryDTO{category}, "chat")
	if len(segments) != 2 || segments[0].input.CategoryID == nil || *segments[0].input.CategoryID != category.ID {
		t.Errorf("normalized AI category match = %+v, want category %q", segments, category.ID)
	}
}

func TestNormalizedCategoryAmbiguityIsNotGuessed(t *testing.T) {
	categories := []CategoryDTO{
		{ID: "food-1", Name: "Makanan & Minuman", Kind: "expense"},
		{ID: "food-2", Name: "Makanan dan Minuman", Kind: "expense"},
	}
	if got := matchCategoryID(categories, "expense", "makanan dan minuman 18rb"); got != "" {
		t.Errorf("ambiguous matchCategoryID = %q, want empty", got)
	}
	if _, ok := matchBudgetProposalCategory(categories, "Makanan & Minuman"); ok {
		t.Error("ambiguous budget category should not match")
	}
	segments := parseAIMultiSegments([]ai.Item{
		{Type: "expense", Amount: 18_000, Description: "Kopi", CategoryName: "Makanan dan Minuman"},
		{Type: "expense", Amount: 20_000, Description: "Roti"},
	}, categories, "chat")
	if len(segments) != 2 || segments[0].input.CategoryID != nil {
		t.Errorf("ambiguous AI category should remain unset: %+v", segments)
	}
}

func TestParseAIMultiSegmentsKeepsPerItemTypeAmountAndCategory(t *testing.T) {
	categories := []CategoryDTO{
		{ID: "food", Name: "Makanan", Kind: "expense"},
		{ID: "salary", Name: "Gaji", Kind: "income"},
	}
	segments := parseAIMultiSegments([]ai.Item{
		{Type: "income", Amount: 5_000_000, Description: "Gaji", CategoryName: "gaji"},
		{Type: "expense", Amount: 20_000, Description: "Kopi", CategoryName: "MAKANAN"},
	}, categories, "chat")
	if len(segments) != 2 {
		t.Fatalf("segments = %d, want 2", len(segments))
	}
	want := []struct {
		kind, description, category string
		amount                      int64
	}{
		{kind: "income", description: "Gaji", category: "salary", amount: 5_000_000},
		{kind: "expense", description: "Kopi", category: "food", amount: 20_000},
	}
	for i, segment := range segments {
		if segment.input.Type != want[i].kind || segment.input.Description != want[i].description ||
			segment.input.Amount != want[i].amount || segment.input.CategoryID == nil ||
			*segment.input.CategoryID != want[i].category {
			t.Errorf("segment[%d] = %+v, want %+v", i, segment.input, want[i])
		}
	}
}

func TestParseAIMultiSegmentsLeavesUnmatchedCategoryEmptyAndRejectsBareVerb(t *testing.T) {
	categories := []CategoryDTO{{ID: "food", Name: "Makanan", Kind: "expense"}}
	unmatched := parseAIMultiSegments([]ai.Item{
		{Type: "expense", Amount: 15_000, Description: "Roti", CategoryName: "Roti"},
		{Type: "expense", Amount: 20_000, Description: "Kopi"},
	}, categories, "chat")
	if len(unmatched) != 2 || unmatched[0].input.CategoryID != nil {
		t.Fatalf("unmatched category should remain empty: %+v", unmatched)
	}
	bare := parseAIMultiSegments([]ai.Item{
		{Type: "expense", Amount: 50_000, Description: "Bayar"},
		{Type: "expense", Amount: 20_000, Description: "Beli"},
	}, categories, "chat")
	if bare != nil {
		t.Fatalf("bare verbs should not produce transactions: %+v", bare)
	}
}

func TestParseAIMultiSegmentsRejectsInvoiceTypes(t *testing.T) {
	segments := parseAIMultiSegments([]ai.Item{
		{Type: "expense", Amount: 20_000, Description: "Kopi"},
		{Type: "payable", Amount: 50_000, Description: "Tagihan listrik"},
	}, nil, "chat")
	if segments != nil {
		t.Fatalf("invoice types must not become transaction segments: %+v", segments)
	}
}
