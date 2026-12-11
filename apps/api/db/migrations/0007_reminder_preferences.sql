-- +goose Up
ALTER TABLE users
    ADD COLUMN daily_reminder_enabled BOOLEAN NOT NULL DEFAULT true,
    ADD COLUMN daily_reminder_hour SMALLINT NOT NULL DEFAULT 20
        CHECK (daily_reminder_hour >= 0 AND daily_reminder_hour <= 23),
    ADD COLUMN bill_reminder_days SMALLINT NOT NULL DEFAULT 3
        CHECK (bill_reminder_days >= 1 AND bill_reminder_days <= 14),
    ADD COLUMN cashflow_alert_enabled BOOLEAN NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE users
    DROP COLUMN IF EXISTS cashflow_alert_enabled,
    DROP COLUMN IF EXISTS bill_reminder_days,
    DROP COLUMN IF EXISTS daily_reminder_hour,
    DROP COLUMN IF EXISTS daily_reminder_enabled;
