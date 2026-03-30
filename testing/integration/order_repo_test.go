package integration

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"order-assesment-task03/testing/setup"
)

func TestOrderRepo_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	tdb := setup.SetupTestMySQL(t)
	repo := NewOrderRepository(tdb.DB)

	runIsolated := func(name string, fn func(t *testing.T, ctx context.Context)) {
		t.Run(name, func(t *testing.T) {
			tdb.TruncateTables(t)

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			fn(t, ctx)
		})
	}

	runIsolated("Insert and retrieve order", func(t *testing.T, ctx context.Context) {
		_, err := tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-001", "acct-100", int64(5000), "pending",
		)
		require.NoError(t, err)

		order, err := repo.Retrieve(ctx, "ord-001")
		require.NoError(t, err)
		require.NotNil(t, order)
		assert.Equal(t, "ord-001", order.ID)
		assert.Equal(t, "acct-100", order.AccountID)
		assert.Equal(t, int64(5000), order.TotalCents)
		assert.Equal(t, "pending", order.Status)
	})

	runIsolated("Update order modifies correct fields", func(t *testing.T, ctx context.Context) {
		_, err := tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-002", "acct-200", int64(3000), "pending",
		)
		require.NoError(t, err)

		order, err := repo.Retrieve(ctx, "ord-002")
		require.NoError(t, err)

		order.AccountID = "acct-300"
		order.Status = "completed"

		err = repo.Update(ctx, order)
		require.NoError(t, err)

		var accountID, status string
		var totalCents int64
		err = tdb.DB.QueryRowContext(ctx,
			`SELECT account_id, total_cents, status FROM orders WHERE id = ?`, "ord-002",
		).Scan(&accountID, &totalCents, &status)

		require.NoError(t, err)
		assert.Equal(t, "acct-300", accountID)
		assert.Equal(t, "completed", status)
		assert.Equal(t, int64(3000), totalCents)
	})

	runIsolated("Retrieve non-existent order returns ErrNoRows", func(t *testing.T, ctx context.Context) {
		_, err := repo.Retrieve(ctx, "does-not-exist")
		assert.ErrorIs(t, err, sql.ErrNoRows)
	})

	runIsolated("Duplicate order ID violates primary key", func(t *testing.T, ctx context.Context) {
		_, err := tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-dup", "acct-100", int64(1000), "pending",
		)
		require.NoError(t, err)

		_, err = tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-dup", "acct-200", int64(2000), "pending",
		)
		require.Error(t, err)
		assert.Contains(t, strings.ToLower(err.Error()), "duplicate")
	})

	runIsolated("Transaction rollback on audit log failure proves atomicity", func(t *testing.T, ctx context.Context) {
		_, err := tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-tx", "acct-100", int64(5000), "pending",
		)
		require.NoError(t, err)

		tx, err := tdb.DB.BeginTx(ctx, nil)
		require.NoError(t, err)

		_, err = tx.ExecContext(ctx,
			`UPDATE orders SET account_id = ?, status = ? WHERE id = ?`,
			"acct-200", "failed", "ord-tx",
		)
		require.NoError(t, err)

		_, err = tx.ExecContext(ctx,
			`INSERT INTO order_audit_logs (order_id, from_account_id, to_account_id, event, amount_cents, created_at)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			"ord-tx", "acct-100", "acct-200", nil, int64(5000), time.Now().UTC(),
		)
		require.Error(t, err)
		require.NoError(t, tx.Rollback())

		var accountID, status string
		err = tdb.DB.QueryRowContext(ctx,
			`SELECT account_id, status FROM orders WHERE id = ?`, "ord-tx",
		).Scan(&accountID, &status)
		require.NoError(t, err)
		assert.Equal(t, "acct-100", accountID)
		assert.Equal(t, "pending", status)

		var auditCount int
		err = tdb.DB.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM order_audit_logs WHERE order_id = ?`, "ord-tx",
		).Scan(&auditCount)
		require.NoError(t, err)
		assert.Zero(t, auditCount)
	})

	runIsolated("Update returns ErrNoRows for a missing order", func(t *testing.T, ctx context.Context) {
		err := repo.Update(ctx, &Order{
			ID:         "missing-order",
			AccountID:  "acct-404",
			TotalCents: 1000,
			Status:     "pending",
		})
		assert.ErrorIs(t, err, sql.ErrNoRows)
	})

	runIsolated("Audit log insertion with all fields", func(t *testing.T, ctx context.Context) {
		_, err := tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-audit", "acct-owner", int64(7500), "completed",
		)
		require.NoError(t, err)

		now := time.Now().UTC().Truncate(time.Microsecond)
		_, err = tdb.DB.ExecContext(ctx,
			`INSERT INTO order_audit_logs (order_id, from_account_id, to_account_id, event, amount_cents, created_at)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			"ord-audit", "acct-from", "acct-to", "order_transferred", int64(7500), now,
		)
		require.NoError(t, err)

		var (
			orderID       string
			fromAccountID string
			toAccountID   string
			event         string
			amountCents   int64
			createdAt     time.Time
		)
		err = tdb.DB.QueryRowContext(ctx,
			`SELECT order_id, from_account_id, to_account_id, event, amount_cents, created_at
			 FROM order_audit_logs WHERE order_id = ?`, "ord-audit",
		).Scan(&orderID, &fromAccountID, &toAccountID, &event, &amountCents, &createdAt)

		require.NoError(t, err)
		assert.Equal(t, "ord-audit", orderID)
		assert.Equal(t, "acct-from", fromAccountID)
		assert.Equal(t, "acct-to", toAccountID)
		assert.Equal(t, "order_transferred", event)
		assert.Equal(t, int64(7500), amountCents)
		assert.Equal(t, now, createdAt.UTC().Truncate(time.Microsecond))
	})

	runIsolated("Concurrent updates respect row-level locking", func(t *testing.T, ctx context.Context) {
		_, err := tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-conc", "acct-100", int64(1000), "pending",
		)
		require.NoError(t, err)

		tx1, err := tdb.DB.BeginTx(ctx, nil)
		require.NoError(t, err)

		_, err = tx1.ExecContext(ctx,
			`UPDATE orders SET status = ? WHERE id = ?`, "completed", "ord-conc",
		)
		require.NoError(t, err)

		errCh := make(chan error, 1)
		go func() {
			tx2, err := tdb.DB.BeginTx(ctx, nil)
			if err != nil {
				errCh <- err
				return
			}
			defer tx2.Rollback()

			if _, err := tx2.ExecContext(ctx, `SET innodb_lock_wait_timeout = 1`); err != nil {
				errCh <- err
				return
			}

			_, err = tx2.ExecContext(ctx,
				`UPDATE orders SET account_id = ? WHERE id = ?`, "acct-200", "ord-conc",
			)
			errCh <- err
		}()

		err = <-errCh
		require.Error(t, err)
		assert.Contains(t, strings.ToLower(err.Error()), "lock wait timeout")

		require.NoError(t, tx1.Commit())

		var status, accountID string
		err = tdb.DB.QueryRowContext(ctx,
			`SELECT status, account_id FROM orders WHERE id = ?`, "ord-conc",
		).Scan(&status, &accountID)
		require.NoError(t, err)
		assert.Equal(t, "completed", status)
		assert.Equal(t, "acct-100", accountID)
	})

	runIsolated("Rejects NULL and empty string account IDs", func(t *testing.T, ctx context.Context) {
		_, err := tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-null", nil, int64(1000), "pending",
		)
		require.Error(t, err)

		_, err = tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-empty", "", int64(1000), "pending",
		)
		require.Error(t, err)
	})

	runIsolated("Accepts boundary values and rejects negative totals", func(t *testing.T, ctx context.Context) {
		maxOrderID := strings.Repeat("o", 36)
		maxAccountID := strings.Repeat("a", 36)

		_, err := tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			maxOrderID, maxAccountID, int64(0), "pending",
		)
		require.NoError(t, err)

		var totalCents int64
		err = tdb.DB.QueryRowContext(ctx,
			`SELECT total_cents FROM orders WHERE id = ?`, maxOrderID,
		).Scan(&totalCents)
		require.NoError(t, err)
		assert.Equal(t, int64(0), totalCents)

		_, err = tdb.DB.ExecContext(ctx,
			`INSERT INTO orders (id, account_id, total_cents, status) VALUES (?, ?, ?, ?)`,
			"ord-negative", "acct-negative", int64(-1), "pending",
		)
		require.Error(t, err)
	})
}
