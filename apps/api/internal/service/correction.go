package service

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
)

// correction is a parsed instruction to change an existing transaction, for
// example "ubah kopi jadi 15rb" or "salah, seharusnya 15rb" (PRD §22.3).
type correction struct {
	match        bool
	target       string // description fragment to find; "" means newest
	targetAmount *int64 // optional original amount mentioned on the target side
	amount       *int64
	description  string // replacement description, "" keeps the current one
}

var (
	// Matches direct edits ("ubah X jadi/menjadi/ke Y") and compound
	// replace requests ("hapus X dan rubah/ganti (nominalnya)? menjadi Y").
	correctionChangeRe = regexp.MustCompile(
		`(?i)^(?:tolong\s+|coba\s+|mohon\s+)?(?:(?:hapus|buang|hilangkan|batalkan)\s+(.+?)\s+(?:dan\s+|lalu\s+|,\s*)?(?:ubah|ganti|rubah|koreksi|edit)\s+(?:(?:nominal(?:nya)?|deskripsi(?:nya)?|harganya)\s+)?(?:jadi|menjadi|ke)|(?:ubah|ganti|rubah|koreksi|edit)\s+(.+?)\s+(?:jadi|menjadi|ke))\s+(.+)$`)
	// "salah, seharusnya <nilai>"
	correctionFixRe = regexp.MustCompile(
		`(?i)^(?:salah|maaf|koreksi)\s*,?\s*(?:seharusnya|harusnya|harus)\s+(.+)$`)
	correctionFillerRe = regexp.MustCompile(
		`\b(?:tadi|tersebut|sebelumnya|yang|terakhir|ini|transaksi|pembelian|pengeluaran|pemasukan|seharga|nominal|sebesar|senilai)\b`)
)

// correctionStopwords keep account, budget and navigation sentences out of the
// correction path: those have their own handlers.
var correctionStopwords = []string{
	"budget", "anggaran", "kategori", "akun", "profil", "pengaturan",
	"riwayat", "cari", "berapa", "laporan",
}

// detectCorrection reports whether a message asks to change an existing
// transaction and, if so, what should change.
func detectCorrection(text string) correction {
	lower := strings.ToLower(strings.TrimSpace(text))
	for _, stop := range correctionStopwords {
		if strings.Contains(lower, stop) {
			return correction{}
		}
	}

	var lhs, rhs string
	switch {
	case correctionChangeRe.MatchString(lower):
		match := correctionChangeRe.FindStringSubmatch(lower)
		if match[1] != "" {
			lhs = match[1]
		} else {
			lhs = match[2]
		}
		rhs = match[3]
	case correctionFixRe.MatchString(lower):
		rhs = correctionFixRe.FindStringSubmatch(lower)[1]
	default:
		return correction{}
	}

	var targetAmount *int64
	if lhs != "" {
		if parsed, ok := parseAmountFromText(lhs); ok {
			targetAmount = &parsed
		}
	}
	amount, description := parseCorrectionValue(rhs)
	target := stripFiller(lhs)
	if amount == nil && description == "" {
		return correction{}
	}
	return correction{
		match:        true,
		target:       target,
		targetAmount: targetAmount,
		amount:       amount,
		description:  description,
	}
}

// parseCorrectionValue reads the right-hand side of a correction: a nominal
// ("15rb"), a description ("teh"), or both ("teh 15rb").
func parseCorrectionValue(raw string) (*int64, string) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	var amount *int64
	if parsed, ok := parseAmountFromText(lower); ok {
		amount = &parsed
		lower = strings.TrimSpace(anyAmountRe.ReplaceAllString(lower, " "))
	}
	return amount, cleanDescription(stripDateWords(lower))
}

// stripFiller reduces the left-hand side to the words that identify the row:
// "kopi tadi" and "pembelian jam tangan fossil 8 jt" become clean fragments.
func stripFiller(raw string) string {
	out := strings.ToLower(strings.TrimSpace(raw))
	out = anyAmountRe.ReplaceAllString(out, " ")
	out = stripDateWords(out)
	out = correctionFillerRe.ReplaceAllString(out, " ")
	return strings.Join(strings.Fields(out), " ")
}

// findCorrectionTarget picks the newest active transaction matching the
// fragment, or the newest transaction when no fragment was given.
func findCorrectionTarget(items []TransactionDTO, target string) *TransactionDTO {
	return findCorrectionTargetMatching(items, target, nil)
}

func findCorrectionTargetMatching(items []TransactionDTO, target string, targetAmount *int64) *TransactionDTO {
	if len(items) == 0 {
		return nil
	}
	if target == "" && targetAmount == nil {
		return &items[0]
	}

	tokens := meaningfulTokens(target)
	var best *TransactionDTO
	bestScore := 0

	for i := range items {
		desc := strings.ToLower(items[i].Description)
		score := 0
		if target != "" {
			if strings.Contains(desc, target) {
				score += 10
			} else {
				matched := 0
				for _, tok := range tokens {
					if strings.Contains(desc, tok) {
						matched++
					}
				}
				if matched == 0 {
					continue
				}
				score += matched * 3
			}
		}
		if targetAmount != nil {
			if items[i].Amount == *targetAmount {
				score += 5
			} else if target == "" {
				continue
			}
		}
		if score > bestScore {
			bestScore = score
			best = &items[i]
		}
	}
	return best
}

func meaningfulTokens(raw string) []string {
	var out []string
	for _, tok := range strings.Fields(strings.ToLower(raw)) {
		if len([]rune(tok)) >= 3 {
			out = append(out, tok)
		}
	}
	return out
}

// correctionTargetFound reports whether the correction's target resolves to an
// active transaction. HandleMessage uses it to decide between the correction
// path and the normal intent flow before any write happens.
func (s *Service) correctionTargetFound(ctx context.Context, q *generated.Queries, userID uuid.UUID, corr correction) bool {
	page, err := s.ListTransactions(ctx, q, userID, ListTransactionsInput{Limit: 50})
	if err != nil {
		return false
	}
	return findCorrectionTargetMatching(page.Items, corr.target, corr.targetAmount) != nil
}

// applyCorrection shows the intended edit as a confirmation card. Like delete,
// a correction never changes a row here: the user must confirm first.
func (s *Service) applyCorrection(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	corr correction,
) (string, Card, error) {
	page, err := s.ListTransactions(ctx, q, userID, ListTransactionsInput{Limit: 50})
	if err != nil {
		return "", Card{}, err
	}

	target := findCorrectionTargetMatching(page.Items, corr.target, corr.targetAmount)
	if target == nil {
		// HandleMessage already fell through when the target was missing; this
		// branch only guards a race between that check and this write.
		body := "Transaksi yang cocok tidak ditemukan."
		if corr.target != "" {
			body = fmt.Sprintf("Tidak ada transaksi berdeskripsi %q. Sebutkan deskripsinya, misalnya: ubah kopi jadi 15rb.", corr.target)
		}
		return body, Card{
			Type:          "clarification",
			Title:         "Transaksi tidak ditemukan",
			Body:          body,
			MissingFields: []string{"target"},
			NeedsReply:    true,
		}, nil
	}

	if corr.amount == nil && corr.description == "" {
		body := "Sebutkan nominal atau deskripsi barunya, misalnya: ubah kopi jadi 15rb."
		return body, Card{
			Type:          "clarification",
			Title:         "Koreksi belum jelas",
			Body:          body,
			MissingFields: []string{"amount"},
			NeedsReply:    true,
		}, nil
	}

	reply := fmt.Sprintf("Transaksi ditemukan: **%s** sebesar Rp%s (%s).",
		target.Description, formatRupiahPlain(target.Amount), shortISODate(target.OccurredAt))
	proposed := &TransactionPatchDTO{Amount: corr.amount}
	if corr.description != "" {
		description := corr.description
		proposed.Description = &description
	}
	return reply, Card{
		Type:        "correction_confirmation",
		Title:       "Koreksi transaksi?",
		Body:        correctionChangeSummary(corr, target),
		Transaction: target,
		Proposed:    proposed,
	}, nil
}

// correctionChangeSummary spells out what a confirmation would change, so the
// card shows the intended edit without having applied it.
func correctionChangeSummary(corr correction, target *TransactionDTO) string {
	var parts []string
	if corr.amount != nil {
		parts = append(parts, fmt.Sprintf("nominal Rp%s menjadi Rp%s", formatRupiahPlain(target.Amount), formatRupiahPlain(*corr.amount)))
	}
	if corr.description != "" {
		parts = append(parts, fmt.Sprintf("deskripsi menjadi %q", corr.description))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Akan diubah: " + strings.Join(parts, ", ") + "."
}
