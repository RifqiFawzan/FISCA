-- +goose Up
ALTER TABLE users
    ADD COLUMN payday_day SMALLINT NOT NULL DEFAULT 1
    CHECK (payday_day >= 1 AND payday_day <= 28);

-- +goose Down
ALTER TABLE users
    DROP COLUMN IF EXISTS payday_day;
