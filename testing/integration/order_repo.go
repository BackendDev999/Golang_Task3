package integration

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var errNilDB = errors.New("nil database")

type Order struct {
	ID         string
	AccountID  string
	TotalCents int64
	Status     string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type OrderRepository struct {
	db *sql.DB
}

func NewOrderRepository(db *sql.DB) *OrderRepository {
	return &OrderRepository{db: db}
}

func (r *OrderRepository) Retrieve(ctx context.Context, id string) (*Order, error) {
	if r == nil || r.db == nil {
		return nil, errNilDB
	}

	row := r.db.QueryRowContext(ctx,
		`SELECT id, account_id, total_cents, status, created_at, updated_at
		 FROM orders WHERE id = ?`,
		id,
	)

	var order Order
	if err := row.Scan(
		&order.ID,
		&order.AccountID,
		&order.TotalCents,
		&order.Status,
		&order.CreatedAt,
		&order.UpdatedAt,
	); err != nil {
		return nil, err
	}

	return &order, nil
}

func (r *OrderRepository) Update(ctx context.Context, order *Order) error {
	if r == nil || r.db == nil {
		return errNilDB
	}
	if order == nil {
		return errors.New("nil order")
	}

	result, err := r.db.ExecContext(ctx,
		`UPDATE orders
		 SET account_id = ?, total_cents = ?, status = ?
		 WHERE id = ?`,
		order.AccountID,
		order.TotalCents,
		order.Status,
		order.ID,
	)
	if err != nil {
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}

	return nil
}
