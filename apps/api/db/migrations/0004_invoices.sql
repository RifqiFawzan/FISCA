-- +goose Up

-- ---------------------------------------------------------------------------
-- invoices (tagihan masuk / payable & invoice keluar / receivable)
--
-- An unpaid invoice never creates a ledger row on its own. When marked paid
-- via POST /invoices/{id}/pay, the service writes a single linked transaction
-- inside the same DB transaction so balances stay accurate without double
-- counting.
-- ---------------------------------------------------------------------------

CREATE TABLE invoices (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    direction       TEXT NOT NULL CHECK (direction IN ('payable', 'receivable')),
    invoice_number  TEXT,
    counterparty    TEXT NOT NULL CHECK (btrim(counterparty) <> ''),
    description     TEXT NOT NULL CHECK (btrim(description) <> ''),
    amount          BIGINT NOT NULL CHECK (amount > 0),
    currency        CHAR(3) NOT NULL DEFAULT 'IDR' CHECK (currency = 'IDR'),
    issue_date      DATE NOT NULL DEFAULT CURRENT_DATE,
    due_date        DATE NOT NULL,
    status          TEXT NOT NULL DEFAULT 'unpaid'
                        CHECK (status IN ('unpaid', 'paid', 'cancelled')),
    paid_at         TIMESTAMPTZ,
    paid_account_id UUID REFERENCES accounts (id) ON DELETE RESTRICT,
    category_id     UUID REFERENCES categories (id) ON DELETE RESTRICT,
    transaction_id  UUID REFERENCES transactions (id) ON DELETE SET NULL,
    notes           TEXT,
    version         INTEGER NOT NULL DEFAULT 1 CHECK (version > 0),
    archived_at     TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT invoices_paid_shape CHECK (
        (status = 'paid' AND paid_at IS NOT NULL)
        OR (status <> 'paid' AND paid_at IS NULL)
    )
);

CREATE INDEX invoices_user_status_due_idx
    ON invoices (user_id, status, due_date ASC, created_at DESC)
    WHERE archived_at IS NULL;

CREATE TRIGGER invoices_set_updated_at
    BEFORE UPDATE ON invoices
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down

DROP TRIGGER IF EXISTS invoices_set_updated_at ON invoices;
DROP TABLE IF EXISTS invoices;
