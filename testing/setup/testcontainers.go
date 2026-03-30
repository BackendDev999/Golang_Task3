package setup

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/docker/go-connections/nat"
	_ "github.com/go-sql-driver/mysql"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	mysqlImage = "mysql:8.0"
	mysqlPort  = "3306/tcp"
	testDSNFmt = "root:testpass@tcp(%s:%s)/testdb?parseTime=true&loc=UTC&charset=utf8mb4"
)

var testSchemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS orders (
		id           VARCHAR(36)   PRIMARY KEY,
		account_id   VARCHAR(36)   NOT NULL,
		total_cents  BIGINT        NOT NULL DEFAULT 0,
		status       VARCHAR(20)   NOT NULL DEFAULT 'pending',
		created_at   TIMESTAMP(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
		updated_at   TIMESTAMP(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
		CONSTRAINT chk_orders_account_id_non_blank CHECK (CHAR_LENGTH(TRIM(account_id)) > 0),
		CONSTRAINT chk_orders_total_non_negative CHECK (total_cents >= 0),
		CONSTRAINT chk_orders_valid_status CHECK (status IN ('pending', 'completed', 'failed')),
		INDEX idx_orders_account (account_id),
		INDEX idx_orders_status (status)
	)`,
	`CREATE TABLE IF NOT EXISTS order_audit_logs (
		id              BIGINT AUTO_INCREMENT PRIMARY KEY,
		order_id        VARCHAR(36)   NOT NULL,
		from_account_id VARCHAR(36)   NOT NULL,
		to_account_id   VARCHAR(36)   NOT NULL,
		event           VARCHAR(50)   NOT NULL,
		amount_cents    BIGINT        NOT NULL DEFAULT 0,
		created_at      TIMESTAMP(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
		CONSTRAINT chk_audit_from_account_non_blank CHECK (CHAR_LENGTH(TRIM(from_account_id)) > 0),
		CONSTRAINT chk_audit_to_account_non_blank CHECK (CHAR_LENGTH(TRIM(to_account_id)) > 0),
		CONSTRAINT chk_audit_event_non_blank CHECK (CHAR_LENGTH(TRIM(event)) > 0),
		CONSTRAINT chk_audit_amount_non_negative CHECK (amount_cents >= 0),
		CONSTRAINT fk_audit_logs_order FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE,
		INDEX idx_audit_order (order_id)
	)`,
	`CREATE TABLE IF NOT EXISTS outbox (
		id            BIGINT AUTO_INCREMENT PRIMARY KEY,
		aggregate_id  VARCHAR(36)   NOT NULL,
		event_type    VARCHAR(50)   NOT NULL,
		payload       JSON          NOT NULL,
		created_at    TIMESTAMP(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
		processed_at  TIMESTAMP(6)  NULL,
		CONSTRAINT chk_outbox_aggregate_id_non_blank CHECK (CHAR_LENGTH(TRIM(aggregate_id)) > 0),
		CONSTRAINT chk_outbox_event_type_non_blank CHECK (CHAR_LENGTH(TRIM(event_type)) > 0),
		INDEX idx_outbox_unprocessed (processed_at)
	)`,
}

// TestDB holds a test database container and its connection.
type TestDB struct {
	Container testcontainers.Container
	DB        *sql.DB
	DSN       string
}

// SetupTestMySQL starts a MySQL container and returns a connected *sql.DB.
// The container is automatically cleaned up when the test finishes.
func SetupTestMySQL(t *testing.T) *TestDB {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	req := testcontainers.ContainerRequest{
		Image:        mysqlImage,
		ExposedPorts: []string{mysqlPort},
		Env: map[string]string{
			"MYSQL_ROOT_PASSWORD": "testpass",
			"MYSQL_DATABASE":      "testdb",
		},
		WaitingFor: wait.ForAll(
			wait.ForSQL(nat.Port(mysqlPort), "mysql", func(host string, port nat.Port) string {
				return fmt.Sprintf(testDSNFmt, host, port.Port())
			}).WithStartupTimeout(90 * time.Second).WithPollInterval(250 * time.Millisecond),
		).WithDeadline(90 * time.Second),
	}

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		t.Fatalf("failed to start MySQL container: %v", err)
	}

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("failed to get container host: %v", err)
	}

	port, err := container.MappedPort(ctx, nat.Port(mysqlPort))
	if err != nil {
		t.Fatalf("failed to get mapped port: %v", err)
	}

	dsn := fmt.Sprintf(testDSNFmt, host, port.Port())
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("failed to open database: %v", err)
	}

	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(2 * time.Minute)

	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("database not ready after container startup: %v", err)
	}

	if err := applySchema(ctx, db); err != nil {
		t.Fatalf("failed to apply schema: %v", err)
	}

	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Logf("failed to close database connection: %v", err)
		}
	})

	t.Cleanup(func() {
		if err := container.Terminate(context.Background()); err != nil {
			t.Logf("failed to terminate container: %v", err)
		}
	})

	return &TestDB{
		Container: container,
		DB:        db,
		DSN:       dsn,
	}
}

// TruncateTables clears all test data between subtests.
func (tdb *TestDB) TruncateTables(t *testing.T) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tx, err := tdb.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("failed to begin cleanup transaction: %v", err)
	}

	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if _, err = tx.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 0"); err != nil {
		t.Fatalf("failed to disable foreign key checks: %v", err)
	}

	tables := []string{"order_audit_logs", "outbox", "orders"}
	for _, table := range tables {
		if _, err = tx.ExecContext(ctx, "TRUNCATE TABLE "+table); err != nil {
			t.Fatalf("failed to truncate %s: %v", table, err)
		}
	}

	if _, err = tx.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 1"); err != nil {
		t.Fatalf("failed to re-enable foreign key checks: %v", err)
	}

	if err = tx.Commit(); err != nil {
		t.Fatalf("failed to commit cleanup transaction: %v", err)
	}
}

func applySchema(ctx context.Context, db *sql.DB) error {
	for _, stmt := range testSchemaStatements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
