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

const invoiceDateLayout = "2006-01-02"

// InvoiceDTO represents a payable bill or receivable client invoice.
// Overdue status is computed against the user's current calendar date.
type InvoiceDTO struct {
	ID              string  `json:"id"`
	Direction       string  `json:"direction"` // payable | receivable
	InvoiceNumber   *string `json:"invoiceNumber"`
	Counterparty    string  `json:"counterparty"`
	Description     string  `json:"description"`
	Amount          int64   `json:"amount"`
	Currency        string  `json:"currency"`
	IssueDate       string  `json:"issueDate"`
	DueDate         string  `json:"dueDate"`
	Status          string  `json:"status"` // unpaid | paid | cancelled
	IsOverdue       bool    `json:"isOverdue"`
	DaysUntilDue    int     `json:"daysUntilDue"`
	PaidAt          *string `json:"paidAt"`
	PaidAccountID   *string `json:"paidAccountId"`
	PaidAccountName *string `json:"paidAccountName"`
	CategoryID      *string `json:"categoryId"`
	CategoryName    *string `json:"categoryName"`
	TransactionID   *string `json:"transactionId"`
	Notes           *string `json:"notes"`
	Version         int32   `json:"version"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt"`
}

// CreateInvoiceInput is the POST /invoices body.
type CreateInvoiceInput struct {
	Direction     string  `json:"direction"`
	InvoiceNumber *string `json:"invoiceNumber"`
	Counterparty  string  `json:"counterparty"`
	Description   string  `json:"description"`
	Amount        int64   `json:"amount"`
	IssueDate     *string `json:"issueDate"`
	DueDate       string  `json:"dueDate"`
	CategoryID    *string `json:"categoryId"`
	Notes         *string `json:"notes"`
}

// UpdateInvoiceInput is the PATCH /invoices/{id} body.
type UpdateInvoiceInput struct {
	Version       int32   `json:"version"`
	Direction     *string `json:"direction"`
	InvoiceNumber *string `json:"invoiceNumber"`
	Counterparty  *string `json:"counterparty"`
	Description   *string `json:"description"`
	Amount        *int64  `json:"amount"`
	IssueDate     *string `json:"issueDate"`
	DueDate       *string `json:"dueDate"`
	CategoryID    *string `json:"categoryId"`
	Notes         *string `json:"notes"`
	Status        *string `json:"status"` // unpaid | cancelled
}

// PayInvoiceInput is the POST /invoices/{id}/pay body.
type PayInvoiceInput struct {
	Version    int32      `json:"version"`
	AccountID  *string    `json:"accountId"`
	CategoryID *string    `json:"categoryId"`
	PaidAt     *time.Time `json:"paidAt"`
}

// PayInvoiceResult returns the settled invoice and the linked ledger transaction.
type PayInvoiceResult struct {
	Invoice     InvoiceDTO     `json:"invoice"`
	Transaction TransactionDTO `json:"transaction"`
	Warnings    []Warning      `json:"warnings"`
}

// ListInvoicesInput filters GET /invoices.
type ListInvoicesInput struct {
	Direction string
	Status    string
	Q         string
	Limit     int
}

// ListInvoices returns invoices ordered by urgency (unpaid & earliest due date first).
func (s *Service) ListInvoices(ctx context.Context, q *generated.Queries, userID uuid.UUID, in ListInvoicesInput) ([]InvoiceDTO, error) {
	if in.Limit <= 0 || in.Limit > 100 {
		in.Limit = 50
	}
	var dirPtr *string
	if d := strings.TrimSpace(in.Direction); d != "" {
		if d != "payable" && d != "receivable" {
			return nil, Invalid("direction", "Arah invoice harus payable atau receivable")
		}
		dirPtr = &d
	}
	var statusPtr *string
	if st := strings.TrimSpace(in.Status); st != "" {
		switch st {
		case "unpaid", "paid", "cancelled", "overdue":
			statusPtr = &st
		default:
			return nil, Invalid("status", "Status invoice tidak valid")
		}
	}
	var qPtr *string
	if query := strings.TrimSpace(in.Q); query != "" {
		qPtr = &query
	}

	nowLocal := s.nowInUserZone(ctx, q, userID)
	rows, err := q.ListInvoicesByUser(ctx, generated.ListInvoicesByUserParams{
		UserID:    pgUUIDValue(userID),
		Direction: dirPtr,
		Status:    statusPtr,
		Today:     dateValue(nowLocal),
		Q:         qPtr,
		PageSize:  int32(in.Limit),
	})
	if err != nil {
		return nil, mapDBError(err)
	}

	cache := newTxNameCache(ctx, q, pgUUIDValue(userID))
	out := make([]InvoiceDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, invoiceDTO(row, nowLocal, cache))
	}
	return out, nil
}

// GetInvoice returns one invoice belonging to userID.
func (s *Service) GetInvoice(ctx context.Context, q *generated.Queries, userID uuid.UUID, id string) (InvoiceDTO, error) {
	invoiceID, err := parseUUID(id)
	if err != nil {
		return InvoiceDTO{}, err
	}
	row, err := q.GetInvoiceForUser(ctx, generated.GetInvoiceForUserParams{
		ID:     pgUUIDValue(invoiceID),
		UserID: pgUUIDValue(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return InvoiceDTO{}, NotFound("Invoice")
	}
	if err != nil {
		return InvoiceDTO{}, mapDBError(err)
	}
	cache := newTxNameCache(ctx, q, pgUUIDValue(userID))
	return invoiceDTO(row, s.nowInUserZone(ctx, q, userID), cache), nil
}

// CreateInvoice creates an unpaid payable bill or receivable client invoice.
func (s *Service) CreateInvoice(ctx context.Context, q *generated.Queries, userID uuid.UUID, in CreateInvoiceInput, wc WriteContext) (InvoiceDTO, error) {
	in.Direction = strings.TrimSpace(in.Direction)
	if in.Direction != "payable" && in.Direction != "receivable" {
		return InvoiceDTO{}, Invalid("direction", "Jenis invoice harus payable (tagihan) atau receivable (piutang)")
	}
	in.Counterparty = strings.TrimSpace(in.Counterparty)
	if in.Counterparty == "" {
		return InvoiceDTO{}, Invalid("counterparty", "Nama pihak terkait wajib diisi")
	}
	if len([]rune(in.Counterparty)) > 120 {
		return InvoiceDTO{}, Invalid("counterparty", "Nama pihak terkait maksimal 120 karakter")
	}
	in.Description = strings.TrimSpace(in.Description)
	if in.Description == "" {
		return InvoiceDTO{}, Invalid("description", "Deskripsi invoice wajib diisi")
	}
	if len([]rune(in.Description)) > 500 {
		return InvoiceDTO{}, Invalid("description", "Deskripsi maksimal 500 karakter")
	}
	if in.Amount <= 0 {
		return InvoiceDTO{}, Invalid("amount", "Nominal harus lebih dari 0")
	}
	if in.Amount > 1_000_000_000_000 {
		return InvoiceDTO{}, Invalid("amount", "Nominal terlalu besar")
	}

	nowLocal := s.nowInUserZone(ctx, q, userID)
	issueDate := periodDate(nowLocal)
	if in.IssueDate != nil && strings.TrimSpace(*in.IssueDate) != "" {
		parsed, err := parseInvoiceDate("issueDate", *in.IssueDate)
		if err != nil {
			return InvoiceDTO{}, err
		}
		issueDate = parsed
	}
	dueDate, err := parseInvoiceDate("dueDate", in.DueDate)
	if err != nil {
		return InvoiceDTO{}, err
	}

	categoryID, err := s.validateInvoiceCategory(ctx, q, userID, in.Direction, in.CategoryID)
	if err != nil {
		return InvoiceDTO{}, err
	}

	invNum := optionalString(in.InvoiceNumber)
	if invNum != nil && len([]rune(*invNum)) > 64 {
		return InvoiceDTO{}, Invalid("invoiceNumber", "Nomor invoice maksimal 64 karakter")
	}

	row, err := q.CreateInvoice(ctx, generated.CreateInvoiceParams{
		UserID:        pgUUIDValue(userID),
		Direction:     in.Direction,
		InvoiceNumber: invNum,
		Counterparty:  in.Counterparty,
		Description:   in.Description,
		Amount:        in.Amount,
		IssueDate:     dateValue(issueDate),
		DueDate:       dateValue(dueDate),
		CategoryID:    categoryID,
		Notes:         optionalString(in.Notes),
	})
	if err != nil {
		return InvoiceDTO{}, mapDBError(err)
	}
	cache := newTxNameCache(ctx, q, pgUUIDValue(userID))
	dto := invoiceDTO(row, nowLocal, cache)
	if err := s.audit(ctx, q, userID, wc, "invoice", row.ID, "create", nil, dto); err != nil {
		return InvoiceDTO{}, err
	}
	return dto, nil
}

// UpdateInvoice edits an unpaid or cancelled invoice using optimistic locking.
func (s *Service) UpdateInvoice(ctx context.Context, q *generated.Queries, userID uuid.UUID, id string, in UpdateInvoiceInput, wc WriteContext) (InvoiceDTO, error) {
	invoiceID, err := parseUUID(id)
	if err != nil {
		return InvoiceDTO{}, err
	}
	if in.Version <= 0 {
		return InvoiceDTO{}, Invalid("version", "Version wajib dikirim")
	}

	before, err := q.GetInvoiceForUser(ctx, generated.GetInvoiceForUserParams{
		ID:     pgUUIDValue(invoiceID),
		UserID: pgUUIDValue(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return InvoiceDTO{}, NotFound("Invoice")
	}
	if err != nil {
		return InvoiceDTO{}, mapDBError(err)
	}
	if before.Status == "paid" {
		return InvoiceDTO{}, Conflict("Invoice yang sudah lunas tidak dapat diubah", nil)
	}

	params := generated.UpdateInvoiceParams{
		Direction:       before.Direction,
		InvoiceNumber:   before.InvoiceNumber,
		Counterparty:    before.Counterparty,
		Description:     before.Description,
		Amount:          before.Amount,
		IssueDate:       before.IssueDate,
		DueDate:         before.DueDate,
		CategoryID:      before.CategoryID,
		Notes:           before.Notes,
		Status:          before.Status,
		ID:              before.ID,
		UserID:          pgUUIDValue(userID),
		ExpectedVersion: in.Version,
	}

	if in.Direction != nil {
		d := strings.TrimSpace(*in.Direction)
		if d != "payable" && d != "receivable" {
			return InvoiceDTO{}, Invalid("direction", "Jenis invoice harus payable atau receivable")
		}
		params.Direction = d
	}
	if in.InvoiceNumber != nil {
		invNum := optionalString(in.InvoiceNumber)
		if invNum != nil && len([]rune(*invNum)) > 64 {
			return InvoiceDTO{}, Invalid("invoiceNumber", "Nomor invoice maksimal 64 karakter")
		}
		params.InvoiceNumber = invNum
	}
	if in.Counterparty != nil {
		v := strings.TrimSpace(*in.Counterparty)
		if v == "" {
			return InvoiceDTO{}, Invalid("counterparty", "Nama pihak terkait wajib diisi")
		}
		if len([]rune(v)) > 120 {
			return InvoiceDTO{}, Invalid("counterparty", "Nama pihak terkait maksimal 120 karakter")
		}
		params.Counterparty = v
	}
	if in.Description != nil {
		v := strings.TrimSpace(*in.Description)
		if v == "" {
			return InvoiceDTO{}, Invalid("description", "Deskripsi invoice wajib diisi")
		}
		if len([]rune(v)) > 500 {
			return InvoiceDTO{}, Invalid("description", "Deskripsi maksimal 500 karakter")
		}
		params.Description = v
	}
	if in.Amount != nil {
		if *in.Amount <= 0 || *in.Amount > 1_000_000_000_000 {
			return InvoiceDTO{}, Invalid("amount", "Nominal harus di antara 1 sampai 1.000.000.000.000")
		}
		params.Amount = *in.Amount
	}
	if in.IssueDate != nil {
		parsed, err := parseInvoiceDate("issueDate", *in.IssueDate)
		if err != nil {
			return InvoiceDTO{}, err
		}
		params.IssueDate = dateValue(parsed)
	}
	if in.DueDate != nil {
		parsed, err := parseInvoiceDate("dueDate", *in.DueDate)
		if err != nil {
			return InvoiceDTO{}, err
		}
		params.DueDate = dateValue(parsed)
	}
	if in.CategoryID != nil {
		catID, err := s.validateInvoiceCategory(ctx, q, userID, params.Direction, in.CategoryID)
		if err != nil {
			return InvoiceDTO{}, err
		}
		params.CategoryID = catID
	} else if params.Direction != before.Direction && before.CategoryID.Valid {
		// Changing direction invalidates an incompatible category unless cleared.
		params.CategoryID = pgtype.UUID{}
	}
	if in.Notes != nil {
		params.Notes = optionalString(in.Notes)
	}
	if in.Status != nil {
		st := strings.TrimSpace(*in.Status)
		if st != "unpaid" && st != "cancelled" {
			return InvoiceDTO{}, Invalid("status", "Status hanya bisa diubah ke unpaid atau cancelled lewat PATCH; pelunasan lewat endpoint pay")
		}
		params.Status = st
	}

	updated, err := q.UpdateInvoice(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return InvoiceDTO{}, Conflict("Invoice sudah berubah, muat ulang data", map[string]any{
			"latestVersion": before.Version,
		})
	}
	if err != nil {
		return InvoiceDTO{}, mapDBError(err)
	}
	cache := newTxNameCache(ctx, q, pgUUIDValue(userID))
	dto := invoiceDTO(updated, s.nowInUserZone(ctx, q, userID), cache)
	if err := s.audit(ctx, q, userID, wc, "invoice", updated.ID, "update", before, dto); err != nil {
		return InvoiceDTO{}, err
	}
	return dto, nil
}

// PayInvoice settles an unpaid invoice and records the matching ledger transaction
// inside the caller's DB transaction so balances and reports stay exact.
func (s *Service) PayInvoice(ctx context.Context, q *generated.Queries, userID uuid.UUID, id string, in PayInvoiceInput, wc WriteContext) (PayInvoiceResult, error) {
	invoiceID, err := parseUUID(id)
	if err != nil {
		return PayInvoiceResult{}, err
	}

	inv, err := q.LockInvoice(ctx, generated.LockInvoiceParams{
		ID:     pgUUIDValue(invoiceID),
		UserID: pgUUIDValue(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return PayInvoiceResult{}, NotFound("Invoice")
	}
	if err != nil {
		return PayInvoiceResult{}, mapDBError(err)
	}
	if inv.Status != "unpaid" {
		return PayInvoiceResult{}, Conflict("Invoice sudah tidak berstatus belum dibayar", map[string]any{"status": inv.Status})
	}
	if in.Version > 0 && in.Version != inv.Version {
		return PayInvoiceResult{}, Conflict("Invoice sudah berubah, muat ulang data", map[string]any{
			"latestVersion": inv.Version,
		})
	}
	expectedVersion := inv.Version

	txType := "expense"
	prefix := "Bayar tagihan: "
	if inv.Direction == "receivable" {
		txType = "income"
		prefix = "Pelunasan invoice: "
	}

	var catPtr *string
	if in.CategoryID != nil && strings.TrimSpace(*in.CategoryID) != "" {
		catPtr = in.CategoryID
	} else if inv.CategoryID.Valid {
		catPtr = uuidPtr(inv.CategoryID)
	}

	desc := prefix + inv.Description
	if !strings.Contains(strings.ToLower(inv.Description), strings.ToLower(inv.Counterparty)) {
		desc += " (" + inv.Counterparty + ")"
	}
	if runes := []rune(desc); len(runes) > 500 {
		desc = string(runes[:500])
	}

	paidAt := s.NowUTC()
	if in.PaidAt != nil {
		paidAt = in.PaidAt.UTC()
	}

	tx, warnings, err := s.CreateTransaction(ctx, q, userID, CreateTransactionInput{
		Type:         txType,
		Amount:       inv.Amount,
		Description:  desc,
		CategoryID:   catPtr,
		AccountID:    in.AccountID,
		MerchantName: &inv.Counterparty,
		OccurredAt:   &paidAt,
		Notes:        inv.Notes,
		Source:       "manual",
	}, wc)
	if err != nil {
		return PayInvoiceResult{}, err
	}

	accountUUID, err := pgUUIDOpt(tx.AccountID)
	if err != nil {
		return PayInvoiceResult{}, err
	}
	txUUID, err := parseUUID(tx.ID)
	if err != nil {
		return PayInvoiceResult{}, err
	}

	updated, err := q.MarkInvoicePaid(ctx, generated.MarkInvoicePaidParams{
		PaidAt:          timeStampValue(paidAt),
		PaidAccountID:   accountUUID,
		TransactionID:   pgUUIDValue(txUUID),
		ID:              inv.ID,
		UserID:          pgUUIDValue(userID),
		ExpectedVersion: expectedVersion,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return PayInvoiceResult{}, Conflict("Invoice sudah berubah, muat ulang data", nil)
	}
	if err != nil {
		return PayInvoiceResult{}, mapDBError(err)
	}

	cache := newTxNameCache(ctx, q, pgUUIDValue(userID))
	dto := invoiceDTO(updated, s.nowInUserZone(ctx, q, userID), cache)
	if err := s.audit(ctx, q, userID, wc, "invoice", updated.ID, "pay", inv, dto); err != nil {
		return PayInvoiceResult{}, err
	}

	return PayInvoiceResult{
		Invoice:     dto,
		Transaction: tx,
		Warnings:    warnings,
	}, nil
}

// ArchiveInvoice soft-deletes an invoice without touching linked ledger rows.
func (s *Service) ArchiveInvoice(ctx context.Context, q *generated.Queries, userID uuid.UUID, id string, wc WriteContext) error {
	invoiceID, err := parseUUID(id)
	if err != nil {
		return err
	}
	before, err := q.GetInvoiceForUser(ctx, generated.GetInvoiceForUserParams{
		ID:     pgUUIDValue(invoiceID),
		UserID: pgUUIDValue(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return NotFound("Invoice")
	}
	if err != nil {
		return mapDBError(err)
	}
	if err := q.ArchiveInvoice(ctx, generated.ArchiveInvoiceParams{
		ID:     before.ID,
		UserID: pgUUIDValue(userID),
	}); err != nil {
		return mapDBError(err)
	}
	return s.audit(ctx, q, userID, wc, "invoice", before.ID, "archive", before, nil)
}

func (s *Service) validateInvoiceCategory(ctx context.Context, q *generated.Queries, userID uuid.UUID, direction string, raw *string) (pgtype.UUID, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return pgtype.UUID{}, nil
	}
	catID, err := parseUUID(*raw)
	if err != nil {
		return pgtype.UUID{}, err
	}
	cat, err := q.GetCategoryForUser(ctx, generated.GetCategoryForUserParams{
		ID:     pgUUIDValue(catID),
		UserID: pgUUIDValue(userID),
	})
	if err != nil || cat.ArchivedAt.Valid {
		return pgtype.UUID{}, NotFound("Kategori")
	}
	expectedKind := "expense"
	if direction == "receivable" {
		expectedKind = "income"
	}
	if cat.Kind != expectedKind {
		return pgtype.UUID{}, Invalid("categoryId", "Kategori tidak sesuai dengan arah invoice")
	}
	return cat.ID, nil
}

func parseInvoiceDate(field, raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, Invalid(field, "Tanggal wajib diisi (YYYY-MM-DD)")
	}
	parsed, err := time.ParseInLocation(invoiceDateLayout, trimmed, time.UTC)
	if err != nil {
		return time.Time{}, Invalid(field, "Format tanggal harus YYYY-MM-DD")
	}
	return parsed, nil
}

func invoiceDTO(row generated.Invoice, nowLocal time.Time, names *txNameCache) InvoiceDTO {
	today := periodDate(nowLocal)
	due := periodDate(row.DueDate.Time)
	daysUntilDue := int(due.Sub(today).Hours() / 24)
	isOverdue := row.Status == "unpaid" && due.Before(today)

	dto := InvoiceDTO{
		ID:            uuidString(row.ID),
		Direction:     row.Direction,
		InvoiceNumber: row.InvoiceNumber,
		Counterparty:  row.Counterparty,
		Description:   row.Description,
		Amount:        row.Amount,
		Currency:      row.Currency,
		IssueDate:     dateString(row.IssueDate),
		DueDate:       dateString(row.DueDate),
		Status:        row.Status,
		IsOverdue:     isOverdue,
		DaysUntilDue:  daysUntilDue,
		PaidAt:        timePtr(row.PaidAt),
		PaidAccountID: uuidPtr(row.PaidAccountID),
		CategoryID:    uuidPtr(row.CategoryID),
		TransactionID: uuidPtr(row.TransactionID),
		Notes:         row.Notes,
		Version:       row.Version,
		CreatedAt:     timestamp(row.CreatedAt).Format(time.RFC3339),
		UpdatedAt:     timestamp(row.UpdatedAt).Format(time.RFC3339),
	}
	if names != nil {
		if name, ok := names.account(row.PaidAccountID); ok {
			dto.PaidAccountName = &name
		}
		if cat, ok := names.category(row.CategoryID); ok {
			dto.CategoryName = &cat.Name
		}
	}
	return dto
}
