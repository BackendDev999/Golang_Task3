package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const wireMockImage = "wiremock/wiremock:3.13.2"

// Payment Client (the code under test).
type PaymentClient struct {
	baseURL      string
	httpClient   *http.Client
	maxRetries   int
	retryBackoff time.Duration
}

type PaymentClientOption func(*PaymentClient)

type ChargeRequest struct {
	OrderID     string `json:"order_id"`
	AmountCents int64  `json:"amount_cents"`
	Currency    string `json:"currency"`
}

type ChargeResponse struct {
	TransactionID string `json:"transaction_id"`
	Status        string `json:"status"`
}

type paymentHTTPError struct {
	StatusCode int
	Body       string
}

func (e paymentHTTPError) Error() string {
	return fmt.Sprintf("payment failed with status %d: %s", e.StatusCode, e.Body)
}

func NewPaymentClient(baseURL string, timeout time.Duration, opts ...PaymentClientOption) *PaymentClient {
	client := &PaymentClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}

	for _, opt := range opts {
		opt(client)
	}

	return client
}

func WithRetryPolicy(maxRetries int, retryBackoff time.Duration) PaymentClientOption {
	return func(client *PaymentClient) {
		if maxRetries < 0 {
			maxRetries = 0
		}
		client.maxRetries = maxRetries
		client.retryBackoff = retryBackoff
	}
}

func (c *PaymentClient) Charge(ctx context.Context, req ChargeRequest) (*ChargeResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal charge request: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		resp, statusCode, err := c.chargeOnce(ctx, body, req.OrderID)
		if err == nil {
			return resp, nil
		}

		lastErr = err
		if !c.shouldRetry(ctx, attempt, statusCode, err) {
			break
		}

		if err := sleepWithContext(ctx, c.backoffDelay(attempt)); err != nil {
			return nil, fmt.Errorf("payment request failed: %w", err)
		}
	}

	return nil, lastErr
}

func (c *PaymentClient) chargeOnce(ctx context.Context, body []byte, orderID string) (*ChargeResponse, int, error) {
	httpReq, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		c.baseURL+"/api/v1/charges",
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, 0, fmt.Errorf("create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Idempotency-Key", orderID)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, 0, fmt.Errorf("payment request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode >= http.StatusBadRequest {
		return nil, resp.StatusCode, paymentHTTPError{
			StatusCode: resp.StatusCode,
			Body:       string(respBody),
		}
	}

	var chargeResp ChargeResponse
	if err := json.Unmarshal(respBody, &chargeResp); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("unmarshal response: %w", err)
	}

	return &chargeResp, resp.StatusCode, nil
}

func (c *PaymentClient) shouldRetry(ctx context.Context, attempt int, statusCode int, err error) bool {
	if attempt >= c.maxRetries || ctx.Err() != nil {
		return false
	}

	if statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}

	return false
}

func (c *PaymentClient) backoffDelay(attempt int) time.Duration {
	if c.retryBackoff <= 0 {
		return 0
	}

	delay := c.retryBackoff
	for i := 0; i < attempt; i++ {
		delay *= 2
	}
	return delay
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// WireMock setup.
type WireMockContainer struct {
	Container testcontainers.Container
	BaseURL   string
}

func setupWireMock(t *testing.T) *WireMockContainer {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	req := testcontainers.ContainerRequest{
		Image:        wireMockImage,
		ExposedPorts: []string{"8080/tcp"},
		WaitingFor: wait.ForHTTP("/__admin/mappings").
			WithPort("8080/tcp").
			WithStatusCodeMatcher(func(status int) bool { return status == http.StatusOK }).
			WithStartupTimeout(30 * time.Second),
	}

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		t.Fatalf("failed to start WireMock: %v", err)
	}

	t.Cleanup(func() {
		if err := container.Terminate(context.Background()); err != nil {
			t.Logf("failed to terminate WireMock: %v", err)
		}
	})

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("failed to get WireMock host: %v", err)
	}

	port, err := container.MappedPort(ctx, "8080")
	if err != nil {
		t.Fatalf("failed to get WireMock port: %v", err)
	}

	return &WireMockContainer{
		Container: container,
		BaseURL:   fmt.Sprintf("http://%s:%s", host, port.Port()),
	}
}

// stubWireMock registers a stub mapping in WireMock.
func stubWireMock(t *testing.T, baseURL string, mapping string) {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, baseURL+"/__admin/mappings", strings.NewReader(mapping))
	if err != nil {
		t.Fatalf("create stub request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("register stub: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("failed to register stub (status %d): %s", resp.StatusCode, string(body))
	}
}

// resetWireMock clears all stubs and request history between tests.
func resetWireMock(t *testing.T, baseURL string) {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, baseURL+"/__admin/reset", nil)
	if err != nil {
		t.Fatalf("create reset request: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("reset WireMock: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("reset WireMock failed (status %d): %s", resp.StatusCode, string(body))
	}
}

func countChargeRequests(t *testing.T, baseURL string) int {
	t.Helper()

	reqBody := `{
		"method": "POST",
		"urlPath": "/api/v1/charges"
	}`

	req, err := http.NewRequest(http.MethodPost, baseURL+"/__admin/requests/count", strings.NewReader(reqBody))
	if err != nil {
		t.Fatalf("create request count call: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("count requests: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read request count response: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("request count failed (status %d): %s", resp.StatusCode, string(body))
	}

	var payload struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode request count response: %v", err)
	}

	return payload.Count
}

// Tests.
func TestPaymentClient_ExternalAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	wm := setupWireMock(t)

	runScenario := func(name string, fn func(t *testing.T, ctx context.Context)) {
		t.Run(name, func(t *testing.T) {
			resetWireMock(t, wm.BaseURL)

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			fn(t, ctx)
		})
	}

	runScenario("Successful charge", func(t *testing.T, ctx context.Context) {
		stubWireMock(t, wm.BaseURL, `{
			"request": {
				"method": "POST",
				"urlPath": "/api/v1/charges",
				"headers": {
					"Idempotency-Key": {"equalTo": "ord-001"}
				}
			},
			"response": {
				"status": 200,
				"headers": {"Content-Type": "application/json"},
				"jsonBody": {
					"transaction_id": "txn-abc-123",
					"status": "captured"
				}
			}
		}`)

		client := NewPaymentClient(wm.BaseURL, 5*time.Second)

		resp, err := client.Charge(ctx, ChargeRequest{
			OrderID:     "ord-001",
			AmountCents: 5000,
			Currency:    "USD",
		})

		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "txn-abc-123", resp.TransactionID)
		assert.Equal(t, "captured", resp.Status)
		assert.Equal(t, 1, countChargeRequests(t, wm.BaseURL))
	})

	runScenario("Payment declined does not retry permanent failures", func(t *testing.T, ctx context.Context) {
		stubWireMock(t, wm.BaseURL, `{
			"request": {
				"method": "POST",
				"urlPath": "/api/v1/charges"
			},
			"response": {
				"status": 400,
				"headers": {"Content-Type": "application/json"},
				"jsonBody": {
					"error": "card_declined",
					"message": "Insufficient funds"
				}
			}
		}`)

		client := NewPaymentClient(wm.BaseURL, 5*time.Second, WithRetryPolicy(3, 10*time.Millisecond))

		resp, err := client.Charge(ctx, ChargeRequest{
			OrderID:     "ord-002",
			AmountCents: 999999,
			Currency:    "USD",
		})

		assert.Nil(t, resp)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "400")
		assert.Equal(t, 1, countChargeRequests(t, wm.BaseURL))
	})

	runScenario("Server error surfaces after retries are exhausted", func(t *testing.T, ctx context.Context) {
		stubWireMock(t, wm.BaseURL, `{
			"request": {
				"method": "POST",
				"urlPath": "/api/v1/charges"
			},
			"response": {
				"status": 500,
				"headers": {"Content-Type": "application/json"},
				"jsonBody": {
					"error": "internal_error",
					"message": "Something went wrong"
				}
			}
		}`)

		client := NewPaymentClient(wm.BaseURL, 5*time.Second, WithRetryPolicy(1, 10*time.Millisecond))

		resp, err := client.Charge(ctx, ChargeRequest{
			OrderID:     "ord-003",
			AmountCents: 3000,
			Currency:    "USD",
		})

		assert.Nil(t, resp)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "500")
		assert.Equal(t, 2, countChargeRequests(t, wm.BaseURL))
	})

	runScenario("Retries transient failures and eventually succeeds", func(t *testing.T, ctx context.Context) {
		stubWireMock(t, wm.BaseURL, `{
			"scenarioName": "charge-retry",
			"requiredScenarioState": "Started",
			"newScenarioState": "second-attempt",
			"request": {
				"method": "POST",
				"urlPath": "/api/v1/charges"
			},
			"response": {
				"status": 500,
				"headers": {"Content-Type": "application/json"},
				"jsonBody": {
					"error": "internal_error"
				}
			}
		}`)

		stubWireMock(t, wm.BaseURL, `{
			"scenarioName": "charge-retry",
			"requiredScenarioState": "second-attempt",
			"newScenarioState": "succeeded",
			"request": {
				"method": "POST",
				"urlPath": "/api/v1/charges"
			},
			"response": {
				"status": 502,
				"headers": {"Content-Type": "application/json"},
				"jsonBody": {
					"error": "gateway_error"
				}
			}
		}`)

		stubWireMock(t, wm.BaseURL, `{
			"scenarioName": "charge-retry",
			"requiredScenarioState": "succeeded",
			"request": {
				"method": "POST",
				"urlPath": "/api/v1/charges"
			},
			"response": {
				"status": 200,
				"headers": {"Content-Type": "application/json"},
				"jsonBody": {
					"transaction_id": "txn-recovered",
					"status": "captured"
				}
			}
		}`)

		client := NewPaymentClient(wm.BaseURL, 5*time.Second, WithRetryPolicy(2, 10*time.Millisecond))

		resp, err := client.Charge(ctx, ChargeRequest{
			OrderID:     "ord-retry",
			AmountCents: 3000,
			Currency:    "USD",
		})

		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "txn-recovered", resp.TransactionID)
		assert.Equal(t, "captured", resp.Status)
		assert.Equal(t, 3, countChargeRequests(t, wm.BaseURL))
	})

	runScenario("Timeout returns a net timeout error without flakiness", func(t *testing.T, ctx context.Context) {
		stubWireMock(t, wm.BaseURL, `{
			"request": {
				"method": "POST",
				"urlPath": "/api/v1/charges"
			},
			"response": {
				"status": 200,
				"fixedDelayMilliseconds": 750,
				"headers": {"Content-Type": "application/json"},
				"jsonBody": {
					"transaction_id": "txn-slow",
					"status": "captured"
				}
			}
		}`)

		client := NewPaymentClient(wm.BaseURL, 150*time.Millisecond)

		resp, err := client.Charge(ctx, ChargeRequest{
			OrderID:     "ord-004",
			AmountCents: 2000,
			Currency:    "USD",
		})

		assert.Nil(t, resp)
		require.Error(t, err)

		var netErr net.Error
		require.ErrorAs(t, err, &netErr)
		assert.True(t, netErr.Timeout())
	})

	runScenario("Invalid JSON response returns a decoding error", func(t *testing.T, ctx context.Context) {
		stubWireMock(t, wm.BaseURL, `{
			"request": {
				"method": "POST",
				"urlPath": "/api/v1/charges"
			},
			"response": {
				"status": 200,
				"headers": {"Content-Type": "application/json"},
				"body": "{invalid-json"
			}
		}`)

		client := NewPaymentClient(wm.BaseURL, 5*time.Second)

		resp, err := client.Charge(ctx, ChargeRequest{
			OrderID:     "ord-bad-json",
			AmountCents: 1500,
			Currency:    "EUR",
		})

		assert.Nil(t, resp)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unmarshal response")
	})

	runScenario("Correct request format sent", func(t *testing.T, ctx context.Context) {
		stubWireMock(t, wm.BaseURL, `{
			"request": {
				"method": "POST",
				"urlPath": "/api/v1/charges",
				"headers": {
					"Content-Type": {"equalTo": "application/json"},
					"Idempotency-Key": {"equalTo": "ord-005"}
				},
				"bodyPatterns": [
					{
						"equalToJson": "{\"order_id\":\"ord-005\",\"amount_cents\":1500,\"currency\":\"EUR\"}"
					}
				]
			},
			"response": {
				"status": 200,
				"headers": {"Content-Type": "application/json"},
				"jsonBody": {
					"transaction_id": "txn-format-check",
					"status": "captured"
				}
			}
		}`)

		client := NewPaymentClient(wm.BaseURL, 5*time.Second)

		resp, err := client.Charge(ctx, ChargeRequest{
			OrderID:     "ord-005",
			AmountCents: 1500,
			Currency:    "EUR",
		})

		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "txn-format-check", resp.TransactionID)
		assert.Equal(t, 1, countChargeRequests(t, wm.BaseURL))
	})
}
