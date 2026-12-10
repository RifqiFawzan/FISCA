-- name: ListSubscriptions :many
SELECT * FROM subscriptions WHERE user_id = $1 ORDER BY due_date, name;

-- name: CreateSubscription :one
INSERT INTO subscriptions (user_id, name, amount, due_date, cycle, notes)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: UpdateSubscription :one
UPDATE subscriptions SET name = $3, amount = $4, due_date = $5, cycle = $6,
    notes = $7, updated_at = now()
WHERE id = $1 AND user_id = $2 RETURNING *;

-- name: DeleteSubscription :execrows
DELETE FROM subscriptions WHERE id = $1 AND user_id = $2;
