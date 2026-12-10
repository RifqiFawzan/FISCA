package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
)

// learnedCategory is one user-approved category correction pulled from audit
// logs: a description that the user re-categorised and the category they chose.
type learnedCategory struct {
	Description  string
	Type         string
	CategoryID   string
	CategoryName string
}

// learnedCategoryCorrectionLimit bounds how many corrections are read for one
// suggestion, so a long history never turns the assistant into a full-table scan.
const learnedCategoryCorrectionLimit = 200

// listLearnedCategoryCorrections reads the user's approved category corrections.
// It returns only rows where a human actor changed the category of a still-active
// transaction to a non-archived, matching-kind category.
func (s *Service) listLearnedCategoryCorrections(ctx context.Context, q *generated.Queries, userID uuid.UUID) ([]learnedCategory, error) {
	rows, err := q.ListUserCategoryCorrections(ctx, generated.ListUserCategoryCorrectionsParams{
		UserID: pgUUIDValue(userID),
		Limit:  learnedCategoryCorrectionLimit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]learnedCategory, 0, len(rows))
	for _, row := range rows {
		out = append(out, learnedCategory{
			Description:  row.Description,
			Type:         row.Type,
			CategoryID:   uuidString(row.CategoryID),
			CategoryName: row.CategoryName,
		})
	}
	return out, nil
}

// suggestLearnedCategory returns the category the user chose for a similar past
// transaction, or nil when history has no unambiguous match. A match is exact
// (normalised descriptions equal) or strongly similar (one side's meaningful
// tokens are contained in the other's). When several corrections point at
// different categories at the same strength, the result is nil so a wrong guess
// is never applied.
func suggestLearnedCategory(learned []learnedCategory, kind, description string) *learnedCategory {
	kind = strings.TrimSpace(kind)
	description = strings.TrimSpace(description)
	if len(learned) == 0 || description == "" {
		return nil
	}

	bestTier := 0
	var best *learnedCategory
	conflict := false
	for i := range learned {
		entry := &learned[i]
		if entry.Type != kind {
			continue
		}
		tier := learnedMatchTier(entry.Description, description)
		if tier == 0 {
			continue
		}
		switch {
		case tier > bestTier:
			bestTier = tier
			best = entry
			conflict = false
		case tier == bestTier && best != nil && best.CategoryID != entry.CategoryID:
			conflict = true
		}
	}
	if conflict || best == nil {
		return nil
	}
	return best
}

// learnedMatchTier rates how closely an incoming description matches a learned
// one: 2 exact, 1 strongly similar, 0 no match.
func learnedMatchTier(learnedDesc, incoming string) int {
	learnedNorm := normalizeCategoryName(learnedDesc)
	incomingNorm := normalizeCategoryName(incoming)
	if learnedNorm == "" || incomingNorm == "" {
		return 0
	}
	if learnedNorm == incomingNorm {
		return 2
	}

	learnedTokens := meaningfulTokens(learnedNorm)
	incomingTokens := meaningfulTokens(incomingNorm)
	if len(learnedTokens) == 0 || len(incomingTokens) == 0 {
		return 0
	}
	if tokenSetContained(learnedTokens, incomingTokens) || tokenSetContained(incomingTokens, learnedTokens) {
		return 1
	}
	return 0
}

// tokenSetContained reports whether every token in a is present in b.
func tokenSetContained(a, b []string) bool {
	set := make(map[string]struct{}, len(b))
	for _, token := range b {
		set[token] = struct{}{}
	}
	for _, token := range a {
		if _, ok := set[token]; !ok {
			return false
		}
	}
	return true
}

// learnedCategoryWarning is the transparent note shown on a card whose category
// came from a past correction rather than the message itself.
func learnedCategoryWarning(categoryName string) Warning {
	return Warning{
		Type:    "LEARNED_CATEGORY",
		Message: fmt.Sprintf("Kategori mengikuti koreksi transaksi serupa sebelumnya: %s. Ubah bila kurang tepat.", categoryName),
	}
}

func (s *Service) applyLearnedCategorySuggestion(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	input *CreateTransactionInput,
) *Warning {
	if input.CategoryID != nil || (input.Type != "income" && input.Type != "expense") {
		return nil
	}
	learned, err := s.listLearnedCategoryCorrections(ctx, q, userID)
	if err != nil {
		return nil
	}
	suggestion := suggestLearnedCategory(learned, input.Type, input.Description)
	if suggestion == nil {
		return nil
	}
	categoryID := suggestion.CategoryID
	input.CategoryID = &categoryID
	warning := learnedCategoryWarning(suggestion.CategoryName)
	return &warning
}
