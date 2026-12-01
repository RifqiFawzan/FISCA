-- ---------------------------------------------------------------------------
-- invoices (tagihan masuk / payable & invoice keluar / receivable)
-- ---------------------------------------------------------------------------

-- name: CreateInvoice :one
INSERT INTO invoices (
    user_id,
    direction,
    invoice_number,
    counterparty,
    description,
    amount,
    issue_date,
    due_date,
    category_id,
    notes
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
)
RETURNING *;

-- name: GetInvoiceForUser :one
SELECT *
FROM invoices
WHERE id = sqlc.arg('id')
  AND user_id = sqlc.arg('user_id')
  AND archived_at IS NULL;

-- name: LockInvoice :one
SELECT *
FROM invoices
WHERE id = sqlc.arg('id')
  AND user_id = sqlc.arg('user_id')
  AND archived_at IS NULL
FOR UPDATE;

-- name: ListInvoicesByUser :many
SELECT *
FROM invoices
WHERE user_id = sqlc.arg('user_id')
  AND archived_at IS NULL
  AND (sqlc.narg('direction')::text IS NULL OR direction = sqlc.narg('direction'))
  AND (
        sqlc.narg('status')::text IS NULL
        OR (sqlc.narg('status')::text = 'overdue' AND status = 'unpaid' AND due_date < sqlc.arg('today')::date)
        OR (sqlc.narg('status')::text <> 'overdue' AND status = sqlc.narg('status'))
      )
  AND (
        sqlc.narg('q')::text IS NULL
        OR counterparty ILIKE '%' || sqlc.narg('q') || '%'
        OR description ILIKE '%' || sqlc.narg('q') || '%'
        OR COALESCE(invoice_number, '') ILIKE '%' || sqlc.narg('q') || '%'
      )
ORDER BY
    CASE WHEN status = 'unpaid' THEN 0 WHEN status = 'paid' THEN 1 ELSE 2 END ASC,
    due_date ASC,
    created_at DESC
LIMIT sqlc.arg('page_size')::int;

-- name: ListUnpaidInvoicesByUser :many
SELECT *
FROM invoices
WHERE user_id = sqlc.arg('user_id')
  AND status = 'unpaid'
  AND archived_at IS NULL
ORDER BY due_date ASC, created_at DESC;

-- name: UpdateInvoice :one
UPDATE invoices
SET direction      = sqlc.arg('direction'),
    invoice_number = sqlc.arg('invoice_number'),
    counterparty   = sqlc.arg('counterparty'),
    description    = sqlc.arg('description'),
    amount         = sqlc.arg('amount'),
    issue_date     = sqlc.arg('issue_date'),
    due_date       = sqlc.arg('due_date'),
    category_id    = sqlc.arg('category_id'),
    notes          = sqlc.arg('notes'),
    status         = sqlc.arg('status'),
    version        = version + 1
WHERE id = sqlc.arg('id')
  AND user_id = sqlc.arg('user_id')
  AND version = sqlc.arg('expected_version')
  AND status <> 'paid'
  AND archived_at IS NULL
RETURNING *;

-- name: MarkInvoicePaid :one
UPDATE invoices
SET status          = 'paid',
    paid_at         = sqlc.arg('paid_at'),
    paid_account_id = sqlc.arg('paid_account_id'),
    transaction_id  = sqlc.arg('transaction_id'),
    version         = version + 1
WHERE id = sqlc.arg('id')
  AND user_id = sqlc.arg('user_id')
  AND version = sqlc.arg('expected_version')
  AND status = 'unpaid'
  AND archived_at IS NULL
RETURNING *;

-- name: ArchiveInvoice :exec
UPDATE invoices
SET archived_at = now()
WHERE id = sqlc.arg('id')
  AND user_id = sqlc.arg('user_id')
  AND archived_at IS NULL;

-- name: SumUnpaidInvoicesDueBetween :one
SELECT
    COALESCE(SUM(CASE WHEN direction = 'payable' THEN amount END), 0)::bigint    AS payable_total,
    COALESCE(SUM(CASE WHEN direction = 'receivable' THEN amount END), 0)::bigint AS receivable_total,
    COALESCE(COUNT(*) FILTER (WHERE direction = 'payable'), 0)::bigint           AS payable_count,
    COALESCE(COUNT(*) FILTER (WHERE direction = 'receivable'), 0)::bigint        AS receivable_count
FROM invoices
WHERE user_id = sqlc.arg('user_id')
  AND status = 'unpaid'
  AND archived_at IS NULL
  AND due_date >= sqlc.arg('from_date')::date
  AND due_date < sqlc.arg('to_date')::date;

-- name: SumUnpaidInvoicesOverdue :one
SELECT
    COALESCE(SUM(CASE WHEN direction = 'payable' THEN amount END), 0)::bigint    AS payable_total,
    COALESCE(SUM(CASE WHEN direction = 'receivable' THEN amount END), 0)::bigint AS receivable_total,
    COALESCE(COUNT(*) FILTER (WHERE direction = 'payable'), 0)::bigint           AS payable_count,
    COALESCE(COUNT(*) FILTER (WHERE direction = 'receivable'), 0)::bigint        AS receivable_count
FROM invoices
WHERE user_id = sqlc.arg('user_id')
  AND status = 'unpaid'
  AND archived_at IS NULL
  AND due_date < sqlc.arg('before_date')::date;
