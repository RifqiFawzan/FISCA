-- +goose Up
CREATE TABLE subscriptions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (btrim(name) <> ''),
    amount BIGINT NOT NULL CHECK (amount > 0),
    due_date DATE NOT NULL,
    cycle TEXT NOT NULL CHECK (cycle IN ('monthly', 'yearly', 'once')),
    notes TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX subscriptions_user_due_idx ON subscriptions(user_id, due_date);

-- +goose Down
DROP TABLE IF EXISTS subscriptions;
