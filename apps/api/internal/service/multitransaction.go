package service

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
)

// segmentSplitRe separates the items of one sentence. Indonesian writers use
// conjunctions as often as commas, so both are treated as separators; the
// plus sign and ampersand are common item separators in casual typing.
var segmentSplitRe = regexp.MustCompile(`\s*(?:,|;|\+|&|\bdan\b|\bterus\b|\blalu\b|\bplus\b|\bsama\s+dengan\b)\s*`)

// multiSegment is one parsed item of a multi-transaction sentence.
type multiSegment struct {
	phrase         string
	input          CreateTransactionInput
	categoryFromAI bool
}

// splitTransactionSegments breaks a sentence into candidate item phrases.
func splitTransactionSegments(text string) []string {
	parts := segmentSplitRe.Split(strings.ToLower(text), -1)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// parseMultiSegments keeps the split only when every part carries its own
// amount and description. Anything less falls back to the single-transaction
// path, so no part of the sentence is silently dropped.
func parseMultiSegments(segments []string, intentType, source string) []multiSegment {
	if len(segments) < 2 {
		return nil
	}
	out := make([]multiSegment, 0, len(segments))
	for _, phrase := range segments {
		amount, ok := parseAmountFromText(phrase)
		if !ok {
			return nil
		}
		// Date words first: stripping amounts first can mangle "tgl 15 oktober"
		// into something stripDateWords no longer recognises.
		description := cleanDescription(stripDateWords(phrase))
		if description == "" {
			return nil
		}
		input := CreateTransactionInput{
			Type:        intentType,
			Amount:      amount,
			Description: description,
			Source:      source,
		}
		if input.Type == "" {
			input.Type = "expense"
		}
		if input.Source == "" {
			input.Source = "chat"
		}
		out = append(out, multiSegment{phrase: phrase, input: input})
	}
	return out
}

// buildMultiInputs decides whether a message should be recorded as several
// transactions. It refuses transfers (each needs from/to) and messages without
// a default account to fall back on, leaving those to the normal path.
func (s *Service) buildMultiInputs(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	text string,
	intentType string,
	source string,
) []multiSegment {
	if intentType == "transfer" {
		return nil
	}
	parsed := parseMultiSegments(splitTransactionSegments(text), intentType, source)
	if parsed == nil {
		return nil
	}
	return s.applyDefaultAccount(ctx, q, userID, parsed)
}

func parseAIMultiSegments(items []ai.Item, categories []CategoryDTO, source string) []multiSegment {
	if len(items) < 2 {
		return nil
	}
	segments := make([]multiSegment, 0, len(items))
	for _, item := range items {
		kind := strings.ToLower(strings.TrimSpace(item.Type))
		description := strings.TrimSpace(item.Description)
		if (kind != "income" && kind != "expense") || item.Amount <= 0 ||
			description == "" || isBareMultiItemDescription(description) {
			return nil
		}
		if source == "" {
			source = "chat"
		}
		input := CreateTransactionInput{
			Type:        kind,
			Amount:      item.Amount,
			Description: description,
			Source:      source,
		}
		if category, matched, ambiguous := matchCategoryByNormalizedName(categories, kind, item.CategoryName); matched && !ambiguous {
			id := category.ID
			input.CategoryID = &id
		}
		segments = append(segments, multiSegment{phrase: description, input: input, categoryFromAI: true})
	}
	return segments
}

func (s *Service) buildMultiInputsFromAI(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	items []ai.Item,
	categories []CategoryDTO,
	source string,
) []multiSegment {
	parsed := parseAIMultiSegments(items, categories, source)
	if parsed == nil {
		return nil
	}
	return s.applyDefaultAccount(ctx, q, userID, parsed)
}

func (s *Service) applyDefaultAccount(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	parsed []multiSegment,
) []multiSegment {
	accounts, err := s.ListAccounts(ctx, q, userID)
	if err != nil {
		return nil
	}
	for _, account := range accounts {
		if account.IsDefault {
			for i := range parsed {
				id := account.ID
				parsed[i].input.AccountID = &id
			}
			return parsed
		}
	}
	// More than one account and no default: let the single path ask which one.
	return nil
}

// createMultiple records every segment inside the caller's transaction, so a
// failure rolls the whole sentence back instead of leaving it half recorded.
func (s *Service) createMultiple(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	segments []multiSegment,
	categories []CategoryDTO,
	wc WriteContext,
) (string, Card, error) {
	created := make([]TransactionDTO, 0, len(segments))
	warnings := make([]Warning, 0, 2)

	// One lookup for the whole batch: history hints apply only where neither the
	// model nor the text resolved a category.
	learned, learnErr := s.listLearnedCategoryCorrections(ctx, q, userID)
	if learnErr != nil {
		learned = nil
	}

	for i := range segments {
		segment := &segments[i]
		if segment.input.CategoryID == nil {
			if !segment.categoryFromAI {
				if id := matchCategoryID(categories, segment.input.Type, segment.phrase); id != "" {
					segment.input.CategoryID = &id
				}
			}
			if segment.input.CategoryID == nil {
				if suggestion := suggestLearnedCategory(learned, segment.input.Type, segment.input.Description); suggestion != nil {
					id := suggestion.CategoryID
					segment.input.CategoryID = &id
					warnings = append(warnings, learnedCategoryWarning(suggestion.CategoryName))
				}
			}
		}
		tx, txWarnings, err := s.CreateTransaction(ctx, q, userID, segment.input, wc)
		if err != nil {
			return "", Card{}, err
		}
		created = append(created, tx)
		warnings = append(warnings, txWarnings...)
	}

	reply := fmt.Sprintf("Siap, %d transaksi dicatat:", len(created))
	for _, tx := range created {
		reply += fmt.Sprintf(" %s Rp%s,", tx.Description, formatRupiahPlain(tx.Amount))
	}
	reply = strings.TrimSuffix(reply, ",") + "."
	if len(warnings) > 0 {
		reply += " " + warnings[0].Message + "."
	}

	return reply, Card{
		Type:        "transaction_result",
		Title:       fmt.Sprintf("%d transaksi dicatat", len(created)),
		Body:        reply,
		Transaction: &created[0],
		Items:       created,
		Warnings:    warnings,
	}, nil
}

func isBareMultiItemDescription(description string) bool {
	normalized := strings.Trim(strings.ToLower(strings.TrimSpace(description)), ".!?")
	switch normalized {
	case "bayar", "beli", "catat", "jual", "terima", "transfer", "kirim":
		return true
	default:
		return isGenericDescription(normalized)
	}
}

// matchCategoryID finds a category whose name appears in the phrase.
func matchCategoryID(categories []CategoryDTO, kind, phrase string) string {
	var exact CategoryDTO
	normalizedPhrase := " " + normalizeCategoryName(phrase) + " "
	for _, category := range categories {
		if category.Kind != kind {
			continue
		}
		normalizedName := normalizeCategoryName(category.Name)
		if normalizedName != "" && strings.Contains(normalizedPhrase, " "+normalizedName+" ") {
			if exact.ID != "" && exact.ID != category.ID {
				return ""
			}
			exact = category
		}
	}
	if exact.ID != "" {
		return exact.ID
	}

	var matched CategoryDTO
	for _, category := range categories {
		if category.Kind != kind {
			continue
		}
		if stringMatchesQuery(strings.ToLower(category.Name), strings.ToLower(phrase)) {
			if matched.ID != "" && matched.ID != category.ID {
				return ""
			}
			matched = category
		}
	}
	return matched.ID
}
