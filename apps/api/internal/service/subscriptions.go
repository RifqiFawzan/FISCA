package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type SubscriptionInput struct {
	Name    string `json:"name"`
	Amount  int64  `json:"amount"`
	DueDate string `json:"dueDate"`
	Cycle   string `json:"cycle"`
	Notes   string `json:"notes"`
}
type SubscriptionDTO struct {
	ID string `json:"id"`
	SubscriptionInput
}

func subscriptionInput(in SubscriptionInput) (SubscriptionInput, time.Time, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Notes = strings.TrimSpace(in.Notes)
	if in.Name == "" || len(in.Name) > 150 {
		return in, time.Time{}, Invalid("name", "Nama wajib diisi (maksimal 150 karakter)")
	}
	if in.Amount <= 0 {
		return in, time.Time{}, Invalid("amount", "Nominal harus lebih dari nol")
	}
	if in.Cycle != "monthly" && in.Cycle != "yearly" && in.Cycle != "once" {
		return in, time.Time{}, Invalid("cycle", "Siklus tidak valid")
	}
	if len(in.Notes) > 1000 {
		return in, time.Time{}, Invalid("notes", "Catatan maksimal 1000 karakter")
	}
	due, err := time.Parse("2006-01-02", in.DueDate)
	if err != nil {
		return in, time.Time{}, Invalid("dueDate", "Tanggal jatuh tempo tidak valid")
	}
	return in, due, nil
}
func subscriptionDTO(row generated.Subscription) SubscriptionDTO {
	return SubscriptionDTO{ID: uuidString(row.ID), SubscriptionInput: SubscriptionInput{Name: row.Name, Amount: row.Amount, DueDate: row.DueDate.Time.Format("2006-01-02"), Cycle: row.Cycle, Notes: row.Notes}}
}
func (s *Service) ListSubscriptions(ctx context.Context, q *generated.Queries, userID uuid.UUID) ([]SubscriptionDTO, error) {
	rows, err := q.ListSubscriptions(ctx, pgUUIDValue(userID))
	if err != nil {
		return nil, mapDBError(err)
	}
	out := make([]SubscriptionDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, subscriptionDTO(row))
	}
	return out, nil
}
func (s *Service) SaveSubscription(ctx context.Context, q *generated.Queries, userID uuid.UUID, id string, in SubscriptionInput) (SubscriptionDTO, error) {
	in, due, err := subscriptionInput(in)
	if err != nil {
		return SubscriptionDTO{}, err
	}
	if id == "" {
		row, err := q.CreateSubscription(ctx, generated.CreateSubscriptionParams{UserID: pgUUIDValue(userID), Name: in.Name, Amount: in.Amount, DueDate: dateValue(due), Cycle: in.Cycle, Notes: in.Notes})
		if err != nil {
			return SubscriptionDTO{}, mapDBError(err)
		}
		return subscriptionDTO(row), nil
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return SubscriptionDTO{}, Invalid("id", "ID langganan tidak valid")
	}
	row, err := q.UpdateSubscription(ctx, generated.UpdateSubscriptionParams{ID: pgUUIDValue(parsed), UserID: pgUUIDValue(userID), Name: in.Name, Amount: in.Amount, DueDate: dateValue(due), Cycle: in.Cycle, Notes: in.Notes})
	if errors.Is(err, pgx.ErrNoRows) {
		return SubscriptionDTO{}, NotFound("Langganan")
	}
	if err != nil {
		return SubscriptionDTO{}, mapDBError(err)
	}
	return subscriptionDTO(row), nil
}
func (s *Service) DeleteSubscription(ctx context.Context, q *generated.Queries, userID uuid.UUID, id string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return Invalid("id", "ID langganan tidak valid")
	}
	count, err := q.DeleteSubscription(ctx, generated.DeleteSubscriptionParams{ID: pgUUIDValue(parsed), UserID: pgUUIDValue(userID)})
	if err != nil {
		return mapDBError(err)
	}
	if count == 0 {
		return NotFound("Langganan")
	}
	return nil
}
