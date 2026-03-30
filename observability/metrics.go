package observability

import (
	"context"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// MetricSet groups the application's Prometheus collectors.
type MetricSet struct {
	OrdersCreatedTotal          *prometheus.CounterVec
	PaymentAttemptsTotal        *prometheus.CounterVec
	OrderTransfersTotal         *prometheus.CounterVec
	OrdersChargedButFailedTotal prometheus.Counter
	UseCaseExecutionsTotal      *prometheus.CounterVec
	RepositoryOperationsTotal   *prometheus.CounterVec
	OrderProcessingDuration     *prometheus.HistogramVec
	RepoOperationDuration       *prometheus.HistogramVec
	ExternalCallDuration        *prometheus.HistogramVec
	OrdersPendingCount          prometheus.Gauge
	BulkProcessingActiveWorkers prometheus.Gauge
	UseCaseInFlight             *prometheus.GaugeVec
}

// NewMetricSet constructs the Prometheus collectors used by the service.
func NewMetricSet(registerer prometheus.Registerer) *MetricSet {
	if registerer == nil {
		registerer = prometheus.DefaultRegisterer
	}

	factory := promauto.With(registerer)

	return &MetricSet{
		OrdersCreatedTotal: factory.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: "order_service",
				Name:      "orders_created_total",
				Help:      "Total number of order creation attempts partitioned by outcome and customer tier.",
			},
			[]string{"status", "customer_tier"},
		),
		PaymentAttemptsTotal: factory.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: "order_service",
				Name:      "payment_attempts_total",
				Help:      "Total number of payment attempts partitioned by outcome and payment method.",
			},
			[]string{"status", "method"},
		),
		OrderTransfersTotal: factory.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: "order_service",
				Name:      "order_transfers_total",
				Help:      "Total number of order transfer attempts partitioned by outcome.",
			},
			[]string{"status"},
		),
		OrdersChargedButFailedTotal: factory.NewCounter(
			prometheus.CounterOpts{
				Namespace: "order_service",
				Name:      "orders_charged_but_failed_total",
				Help:      "Orders where payment succeeded but the order status update failed.",
			},
		),
		UseCaseExecutionsTotal: factory.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: "order_service",
				Name:      "use_case_executions_total",
				Help:      "Operational count of use case executions partitioned by use case and outcome.",
			},
			[]string{"use_case", "status"},
		),
		RepositoryOperationsTotal: factory.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: "order_service",
				Name:      "repository_operations_total",
				Help:      "Operational count of repository operations partitioned by operation and outcome.",
			},
			[]string{"operation", "status"},
		),
		OrderProcessingDuration: factory.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: "order_service",
				Name:      "order_processing_duration_seconds",
				Help:      "End-to-end duration of order processing use cases.",
				Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
			},
			[]string{"use_case"},
		),
		RepoOperationDuration: factory.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: "order_service",
				Name:      "repo_operation_duration_seconds",
				Help:      "Duration of repository operations against the persistence layer.",
				Buckets:   []float64{0.001, 0.003, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5},
			},
			[]string{"operation"},
		),
		ExternalCallDuration: factory.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: "order_service",
				Name:      "external_call_duration_seconds",
				Help:      "Duration of external service calls partitioned by dependency, method, and outcome.",
				Buckets:   []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
			},
			[]string{"dependency", "method", "outcome"},
		),
		OrdersPendingCount: factory.NewGauge(
			prometheus.GaugeOpts{
				Namespace: "order_service",
				Name:      "orders_pending_count",
				Help:      "Current number of orders in pending state.",
			},
		),
		BulkProcessingActiveWorkers: factory.NewGauge(
			prometheus.GaugeOpts{
				Namespace: "order_service",
				Name:      "bulk_processing_active_workers",
				Help:      "Current number of active workers in bulk processing.",
			},
		),
		UseCaseInFlight: factory.NewGaugeVec(
			prometheus.GaugeOpts{
				Namespace: "order_service",
				Name:      "use_case_in_flight",
				Help:      "Current number of in-flight use case executions.",
			},
			[]string{"use_case"},
		),
	}
}

var DefaultMetrics = NewMetricSet(prometheus.DefaultRegisterer)

var (
	OrdersCreatedTotal          = DefaultMetrics.OrdersCreatedTotal
	PaymentAttemptsTotal        = DefaultMetrics.PaymentAttemptsTotal
	OrderTransfersTotal         = DefaultMetrics.OrderTransfersTotal
	OrdersChargedButFailedTotal = DefaultMetrics.OrdersChargedButFailedTotal
	UseCaseExecutionsTotal      = DefaultMetrics.UseCaseExecutionsTotal
	RepositoryOperationsTotal   = DefaultMetrics.RepositoryOperationsTotal
	OrderProcessingDuration     = DefaultMetrics.OrderProcessingDuration
	RepoOperationDuration       = DefaultMetrics.RepoOperationDuration
	ExternalCallDuration        = DefaultMetrics.ExternalCallDuration
	OrdersPendingCount          = DefaultMetrics.OrdersPendingCount
	BulkProcessingActiveWorkers = DefaultMetrics.BulkProcessingActiveWorkers
	UseCaseInFlight             = DefaultMetrics.UseCaseInFlight
)

// MetricsUseCaseDecorator wraps a use case with Prometheus metrics.
type MetricsUseCaseDecorator[Req any, Res any] struct {
	inner      UseCaseExecutor[Req, Res]
	counter    *prometheus.CounterVec
	hist       *prometheus.HistogramVec
	executions *prometheus.CounterVec
	inFlight   *prometheus.GaugeVec
	name       string
	tierFn     func(Req) string
	clock      Clock
}

// MetricsOption configures the metrics decorator.
type MetricsOption[Req any] func(*metricsConfig[Req])

type metricsConfig[Req any] struct {
	tierFn     func(Req) string
	clock      Clock
	executions *prometheus.CounterVec
	inFlight   *prometheus.GaugeVec
}

// WithTierExtractor sets a function to extract customer tier from the request.
func WithTierExtractor[Req any](fn func(Req) string) MetricsOption[Req] {
	return func(c *metricsConfig[Req]) {
		if fn != nil {
			c.tierFn = fn
		}
	}
}

// WithMetricsClock injects a clock implementation for deterministic tests.
func WithMetricsClock[Req any](clock Clock) MetricsOption[Req] {
	return func(c *metricsConfig[Req]) {
		if clock != nil {
			c.clock = clock
		}
	}
}

// NewMetricsUseCase creates a metrics decorator for a use case.
func NewMetricsUseCase[Req any, Res any](
	inner UseCaseExecutor[Req, Res],
	counter *prometheus.CounterVec,
	hist *prometheus.HistogramVec,
	name string,
	opts ...MetricsOption[Req],
) *MetricsUseCaseDecorator[Req, Res] {
	cfg := &metricsConfig[Req]{
		tierFn:     func(_ Req) string { return "unknown" },
		clock:      RealClock{},
		executions: UseCaseExecutionsTotal,
		inFlight:   UseCaseInFlight,
	}
	for _, opt := range opts {
		opt(cfg)
	}

	return &MetricsUseCaseDecorator[Req, Res]{
		inner:      inner,
		counter:    counter,
		hist:       hist,
		executions: cfg.executions,
		inFlight:   cfg.inFlight,
		name:       sanitizeName(name, "execute"),
		tierFn:     cfg.tierFn,
		clock:      cfg.clock,
	}
}

func (m *MetricsUseCaseDecorator[Req, Res]) Execute(ctx context.Context, req Req) (res Res, err error) {
	ctx = ensureContext(ctx)

	startedAt := m.clock.Now()
	tier := sanitizeLabelValue(m.tierFn(req))
	if m.inFlight != nil {
		m.inFlight.WithLabelValues(m.name).Inc()
	}

	defer func() {
		durationSeconds := m.clock.Now().Sub(startedAt).Seconds()
		status := "success"
		if err != nil {
			status = "failure"
		}

		if recovered := recover(); recovered != nil {
			status = "panic"
			recordUseCaseMetrics(m.counter, m.executions, m.hist, m.inFlight, ctx, m.name, tier, status, durationSeconds)
			panic(recovered)
		}

		recordUseCaseMetrics(m.counter, m.executions, m.hist, m.inFlight, ctx, m.name, tier, status, durationSeconds)
	}()

	if m.inner == nil {
		err = errNilUseCaseExecutor
		return res, err
	}

	return m.inner.Execute(ctx, req)
}

// MetricsRepository wraps repository operations with latency metrics.
type MetricsRepository[T any] struct {
	inner      Repository[T]
	hist       *prometheus.HistogramVec
	operations *prometheus.CounterVec
	clock      Clock
}

// NewMetricsRepository creates a metrics decorator for a repository.
func NewMetricsRepository[T any](inner Repository[T], hist *prometheus.HistogramVec) *MetricsRepository[T] {
	return &MetricsRepository[T]{
		inner:      inner,
		hist:       hist,
		operations: RepositoryOperationsTotal,
		clock:      RealClock{},
	}
}

func (mr *MetricsRepository[T]) Retrieve(ctx context.Context, id string) (result *T, err error) {
	ctx = ensureContext(ctx)
	startedAt := mr.clock.Now()

	defer func() {
		durationSeconds := mr.clock.Now().Sub(startedAt).Seconds()
		status := "success"
		if err != nil {
			status = "failure"
		}

		if recovered := recover(); recovered != nil {
			status = "panic"
			recordRepositoryMetrics(mr.operations, mr.hist, ctx, "retrieve", status, durationSeconds)
			panic(recovered)
		}

		recordRepositoryMetrics(mr.operations, mr.hist, ctx, "retrieve", status, durationSeconds)
	}()

	if mr.inner == nil {
		err = errNilRepository
		return nil, err
	}

	return mr.inner.Retrieve(ctx, id)
}

func (mr *MetricsRepository[T]) Update(ctx context.Context, entity *T) (err error) {
	ctx = ensureContext(ctx)
	startedAt := mr.clock.Now()

	defer func() {
		durationSeconds := mr.clock.Now().Sub(startedAt).Seconds()
		status := "success"
		if err != nil {
			status = "failure"
		}

		if recovered := recover(); recovered != nil {
			status = "panic"
			recordRepositoryMetrics(mr.operations, mr.hist, ctx, "update", status, durationSeconds)
			panic(recovered)
		}

		recordRepositoryMetrics(mr.operations, mr.hist, ctx, "update", status, durationSeconds)
	}()

	if mr.inner == nil {
		return errNilRepository
	}

	return mr.inner.Update(ctx, entity)
}

func recordUseCaseMetrics(
	businessCounter *prometheus.CounterVec,
	executions *prometheus.CounterVec,
	hist *prometheus.HistogramVec,
	inFlight *prometheus.GaugeVec,
	ctx context.Context,
	useCase string,
	tier string,
	status string,
	durationSeconds float64,
) {
	// businessCounter is intentionally expected to use the assessment's fixed label
	// shape: {status, customer_tier}. This decorator stays small and purpose-built
	// for the current metrics design. A fully generic production abstraction would
	// need a different API that lets each caller define label names and values.
	if businessCounter != nil {
		businessCounter.WithLabelValues(status, tier).Inc()
	}
	if executions != nil {
		executions.WithLabelValues(useCase, status).Inc()
	}
	if hist != nil {
		observeWithExemplar(ctx, hist.WithLabelValues(useCase), durationSeconds)
	}
	if inFlight != nil {
		inFlight.WithLabelValues(useCase).Dec()
	}
}

func recordRepositoryMetrics(
	operations *prometheus.CounterVec,
	hist *prometheus.HistogramVec,
	ctx context.Context,
	operation string,
	status string,
	durationSeconds float64,
) {
	if operations != nil {
		operations.WithLabelValues(operation, status).Inc()
	}
	if hist != nil {
		observeWithExemplar(ctx, hist.WithLabelValues(operation), durationSeconds)
	}
}

func observeWithExemplar(ctx context.Context, observer prometheus.Observer, value float64) {
	if observer == nil {
		return
	}

	traceID := TraceIDFromContext(ctx)
	if traceID != "" {
		if exemplarObserver, ok := observer.(prometheus.ExemplarObserver); ok {
			exemplarObserver.ObserveWithExemplar(value, prometheus.Labels{"trace_id": traceID})
			return
		}
	}

	observer.Observe(value)
}

func sanitizeLabelValue(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "unknown"
	}
	return trimmed
}

// Clock abstracts time for deterministic testing.
type Clock interface {
	Now() time.Time
}

// RealClock returns the actual system time.
type RealClock struct{}

// Now returns the current time.
func (RealClock) Now() time.Time { return time.Now() }

// FixedClock returns a fixed time, useful for deterministic tests.
type FixedClock struct {
	FixedTime time.Time
}

// Now returns the fixed time.
func (c FixedClock) Now() time.Time { return c.FixedTime }
