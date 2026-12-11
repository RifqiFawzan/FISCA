package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
)

const maxOpeningBalance int64 = 1_000_000_000_000

// CreateAccountInput is the POST /accounts body.
type CreateAccountInput struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	OpeningBalance int64  `json:"openingBalance"`
	IsDefault      bool   `json:"isDefault"`
}

var accountTypes = map[string]struct{}{
	"cash": {}, "bank": {}, "ewallet": {}, "other": {},
}

// ListAccounts returns active accounts with ledger-derived balances.
func (s *Service) ListAccounts(ctx context.Context, q *generated.Queries, userID uuid.UUID) ([]AccountDTO, error) {
	rows, err := q.ListAccountBalances(ctx, pgUUIDValue(userID))
	if err != nil {
		return nil, mapDBError(err)
	}
	out := make([]AccountDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, AccountDTO{
			ID:             uuidString(r.ID),
			Name:           r.Name,
			Type:           r.Type,
			OpeningBalance: r.OpeningBalance,
			Balance:        r.Balance,
			IsDefault:      r.IsDefault,
			CreatedAt:      timestamp(r.CreatedAt).Format(time.RFC3339),
		})
	}
	return out, nil
}

// CreateAccount creates an account. The first account becomes the default.
func (s *Service) CreateAccount(ctx context.Context, q *generated.Queries, userID uuid.UUID, in CreateAccountInput) (AccountDTO, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return AccountDTO{}, Invalid("name", "Nama akun wajib diisi")
	}
	if _, ok := accountTypes[in.Type]; !ok {
		return AccountDTO{}, Invalid("type", "Tipe akun harus cash, bank, ewallet, atau other")
	}
	if in.OpeningBalance < -maxOpeningBalance || in.OpeningBalance > maxOpeningBalance {
		return AccountDTO{}, Invalid("openingBalance", "Saldo awal di luar batas yang diperbolehkan")
	}

	count, err := q.CountActiveAccounts(ctx, pgUUIDValue(userID))
	if err != nil {
		return AccountDTO{}, mapDBError(err)
	}
	makeDefault := in.IsDefault || count == 0
	if makeDefault && count > 0 {
		if err := q.ClearDefaultAccount(ctx, pgUUIDValue(userID)); err != nil {
			return AccountDTO{}, mapDBError(err)
		}
	}

	account, err := q.CreateAccount(ctx, generated.CreateAccountParams{
		UserID:         pgUUIDValue(userID),
		Name:           in.Name,
		Type:           in.Type,
		OpeningBalance: in.OpeningBalance,
		IsDefault:      makeDefault,
	})
	if err != nil {
		return AccountDTO{}, mapDBError(err)
	}
	return accountDTO(account, account.OpeningBalance), nil
}

// UpdateAccountInput is the PATCH /accounts/{id} body.
type UpdateAccountInput struct {
	Name           *string `json:"name"`
	Type           *string `json:"type"`
	OpeningBalance *int64  `json:"openingBalance"`
}

// UpdateAccount renames, retypes, or adjusts the opening balance of an account.
// Current balance remains ledger-derived (opening_balance + active transactions).
func (s *Service) UpdateAccount(ctx context.Context, q *generated.Queries, userID uuid.UUID, accountID string, in UpdateAccountInput, wc WriteContext) (AccountDTO, error) {
	id, err := parseUUID(accountID)
	if err != nil {
		return AccountDTO{}, err
	}
	var name *string
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return AccountDTO{}, Invalid("name", "Nama akun wajib diisi")
		}
		if len([]rune(trimmed)) > 100 {
			return AccountDTO{}, Invalid("name", "Nama akun maksimal 100 karakter")
		}
		name = &trimmed
	}
	var accType *string
	if in.Type != nil {
		trimmed := strings.TrimSpace(*in.Type)
		if _, ok := accountTypes[trimmed]; !ok {
			return AccountDTO{}, Invalid("type", "Tipe akun harus cash, bank, ewallet, atau other")
		}
		accType = &trimmed
	}
	if in.OpeningBalance != nil && (*in.OpeningBalance < -maxOpeningBalance || *in.OpeningBalance > maxOpeningBalance) {
		return AccountDTO{}, Invalid("openingBalance", "Saldo awal di luar batas yang diperbolehkan")
	}

	before, err := q.GetAccountForUser(ctx, generated.GetAccountForUserParams{
		ID:     pgUUIDValue(id),
		UserID: pgUUIDValue(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && before.ArchivedAt.Valid) {
		return AccountDTO{}, NotFound("Akun")
	}
	if err != nil {
		return AccountDTO{}, mapDBError(err)
	}

	after, err := q.UpdateAccount(ctx, generated.UpdateAccountParams{
		Name:           name,
		Type:           accType,
		OpeningBalance: in.OpeningBalance,
		ID:             pgUUIDValue(id),
		UserID:         pgUUIDValue(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AccountDTO{}, NotFound("Akun")
	}
	if err != nil {
		return AccountDTO{}, mapDBError(err)
	}

	if err := s.audit(ctx, q, userID, wc, "account", after.ID, "update", before, after); err != nil {
		return AccountDTO{}, err
	}

	return accountDTO(after, s.accountBalance(ctx, q, userID, after.ID, after.OpeningBalance)), nil
}

// ArchiveAccount soft-deletes an account. Archiving the default promotes the
// next active account so the user always has somewhere to record money.
func (s *Service) ArchiveAccount(ctx context.Context, q *generated.Queries, userID uuid.UUID, accountID string) error {
	id, err := parseUUID(accountID)
	if err != nil {
		return err
	}
	account, err := q.GetAccountForUser(ctx, generated.GetAccountForUserParams{ID: pgUUIDValue(id), UserID: pgUUIDValue(userID)})
	if err != nil {
		return NotFound("Akun")
	}
	if account.ArchivedAt.Valid {
		return NotFound("Akun")
	}

	if err := q.ArchiveAccount(ctx, generated.ArchiveAccountParams{ID: pgUUIDValue(id), UserID: pgUUIDValue(userID)}); err != nil {
		return mapDBError(err)
	}

	if account.IsDefault {
		remaining, err := q.ListAccountsByUser(ctx, pgUUIDValue(userID))
		if err != nil {
			return mapDBError(err)
		}
		if len(remaining) > 0 {
			return q.SetDefaultAccount(ctx, generated.SetDefaultAccountParams{
				ID:     remaining[0].ID,
				UserID: pgUUIDValue(userID),
			})
		}
	}
	return nil
}

// SetDefaultAccount marks one active account as the default.
func (s *Service) SetDefaultAccount(ctx context.Context, q *generated.Queries, userID uuid.UUID, accountID string) (AccountDTO, error) {
	id, err := parseUUID(accountID)
	if err != nil {
		return AccountDTO{}, err
	}
	account, err := q.GetAccountForUser(ctx, generated.GetAccountForUserParams{ID: pgUUIDValue(id), UserID: pgUUIDValue(userID)})
	if err != nil || account.ArchivedAt.Valid {
		return AccountDTO{}, NotFound("Akun")
	}
	if err := q.ClearDefaultAccount(ctx, pgUUIDValue(userID)); err != nil {
		return AccountDTO{}, mapDBError(err)
	}
	if err := q.SetDefaultAccount(ctx, generated.SetDefaultAccountParams{ID: pgUUIDValue(id), UserID: pgUUIDValue(userID)}); err != nil {
		return AccountDTO{}, mapDBError(err)
	}
	account.IsDefault = true
	return accountDTO(account, s.accountBalance(ctx, q, userID, account.ID, account.OpeningBalance)), nil
}

func (s *Service) accountBalance(ctx context.Context, q *generated.Queries, userID uuid.UUID, accountID pgtype.UUID, fallback int64) int64 {
	rows, err := q.ListAccountBalances(ctx, pgUUIDValue(userID))
	if err != nil {
		return fallback
	}
	target := uuidString(accountID)
	for _, r := range rows {
		if uuidString(r.ID) == target {
			return r.Balance
		}
	}
	return fallback
}
