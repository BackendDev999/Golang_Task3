package observability

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.28.0"
	"go.opentelemetry.io/otel/trace"
)

const (
	useCaseTracerScope    = "order-assesment-task03/observability/usecase"
	repositoryTracerScope = "order-assesment-task03/observability/repository"
)

var (
	errNilUseCaseExecutor = errors.New("observability: nil use case executor")
	errNilRepository      = errors.New("observability: nil repository")
)

// TraceIDFromContext extracts the trace ID string from the current span in context.
// Returns an empty string if no active span exists.
func TraceIDFromContext(ctx context.Context) string {
	spanCtx := trace.SpanContextFromContext(ensureContext(ctx))
	if !spanCtx.HasTraceID() {
		return ""
	}
	return spanCtx.TraceID().String()
}

// SpanIDFromContext extracts the span ID string from the current span in context.
func SpanIDFromContext(ctx context.Context) string {
	spanCtx := trace.SpanContextFromContext(ensureContext(ctx))
	if !spanCtx.HasSpanID() {
		return ""
	}
	return spanCtx.SpanID().String()
}

// UseCaseExecutor is the interface that use case interactors implement.
type UseCaseExecutor[Req any, Res any] interface {
	Execute(ctx context.Context, req Req) (Res, error)
}

// TracedUseCaseDecorator wraps a use case with tracing.
type TracedUseCaseDecorator[Req any, Res any] struct {
	inner  UseCaseExecutor[Req, Res]
	tracer trace.Tracer
	name   string
}

// NewTracedUseCase creates a tracing decorator for a use case.
func NewTracedUseCase[Req any, Res any](
	inner UseCaseExecutor[Req, Res],
	name string,
) *TracedUseCaseDecorator[Req, Res] {
	return NewTracedUseCaseWithTracer(inner, name, otel.Tracer(useCaseTracerScope))
}

// NewTracedUseCaseWithTracer creates a tracing decorator with an explicit tracer.
func NewTracedUseCaseWithTracer[Req any, Res any](
	inner UseCaseExecutor[Req, Res],
	name string,
	tracer trace.Tracer,
) *TracedUseCaseDecorator[Req, Res] {
	if tracer == nil {
		tracer = otel.Tracer(useCaseTracerScope)
	}

	return &TracedUseCaseDecorator[Req, Res]{
		inner:  inner,
		tracer: tracer,
		name:   sanitizeName(name, "execute"),
	}
}

func (t *TracedUseCaseDecorator[Req, Res]) Execute(ctx context.Context, req Req) (res Res, err error) {
	ctx = ensureContext(ctx)

	ctx, span := t.tracer.Start(
		ctx,
		fmt.Sprintf("usecase.%s", t.name),
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(
			attribute.String("app.layer", "usecase"),
			attribute.String("app.use_case", t.name),
		),
	)
	defer func() {
		if recovered := recover(); recovered != nil {
			panicErr := panicAsError(recovered)
			span.SetAttributes(attribute.Bool("app.panic", true))
			recordSpanError(span, panicErr, true)
			span.End()
			panic(recovered)
		}

		if err != nil {
			recordSpanError(span, err, false)
		}

		span.End()
	}()

	if t.inner == nil {
		err = errNilUseCaseExecutor
		return res, err
	}

	return t.inner.Execute(ctx, req)
}

// Repository is a minimal interface for demonstrating the decorator.
type Repository[T any] interface {
	Retrieve(ctx context.Context, id string) (*T, error)
	Update(ctx context.Context, entity *T) error
}

// TracedRepository wraps a repository with tracing spans.
type TracedRepository[T any] struct {
	inner  Repository[T]
	tracer trace.Tracer
	entity string
}

// NewTracedRepository creates a tracing decorator for a repository.
func NewTracedRepository[T any](inner Repository[T], entityName string) *TracedRepository[T] {
	return NewTracedRepositoryWithTracer(inner, entityName, otel.Tracer(repositoryTracerScope))
}

// NewTracedRepositoryWithTracer creates a tracing decorator with an explicit tracer.
func NewTracedRepositoryWithTracer[T any](
	inner Repository[T],
	entityName string,
	tracer trace.Tracer,
) *TracedRepository[T] {
	if tracer == nil {
		tracer = otel.Tracer(repositoryTracerScope)
	}

	return &TracedRepository[T]{
		inner:  inner,
		tracer: tracer,
		entity: sanitizeName(entityName, "entity"),
	}
}

func (tr *TracedRepository[T]) Retrieve(ctx context.Context, id string) (result *T, err error) {
	ctx = ensureContext(ctx)

	ctx, span := tr.tracer.Start(
		ctx,
		fmt.Sprintf("repo.%s.retrieve", tr.entity),
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(
			attribute.String("app.layer", "repository"),
			attribute.String("app.repository.entity", tr.entity),
		),
	)
	defer func() {
		if recovered := recover(); recovered != nil {
			panicErr := panicAsError(recovered)
			span.SetAttributes(attribute.Bool("app.panic", true))
			recordSpanError(span, panicErr, true)
			span.End()
			panic(recovered)
		}

		if err != nil {
			recordSpanError(span, err, false)
		}

		span.End()
	}()

	if id != "" {
		span.SetAttributes(attribute.String("app.entity.id", id))
	}

	if tr.inner == nil {
		err = errNilRepository
		return nil, err
	}

	return tr.inner.Retrieve(ctx, id)
}

func (tr *TracedRepository[T]) Update(ctx context.Context, entity *T) (err error) {
	ctx = ensureContext(ctx)

	ctx, span := tr.tracer.Start(
		ctx,
		fmt.Sprintf("repo.%s.update", tr.entity),
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(
			attribute.String("app.layer", "repository"),
			attribute.String("app.repository.entity", tr.entity),
		),
	)
	defer func() {
		if recovered := recover(); recovered != nil {
			panicErr := panicAsError(recovered)
			span.SetAttributes(attribute.Bool("app.panic", true))
			recordSpanError(span, panicErr, true)
			span.End()
			panic(recovered)
		}

		if err != nil {
			recordSpanError(span, err, false)
		}

		span.End()
	}()

	if tr.inner == nil {
		return errNilRepository
	}

	return tr.inner.Update(ctx, entity)
}

// DomainEvent represents a pure domain event with no infrastructure dependencies.
type DomainEvent struct {
	Name       string
	Attributes map[string]any
	OccurredAt time.Time
}

// RecordDomainEvents translates domain events into trace span events.
// This is called from the use case layer after a domain method returns events.
func RecordDomainEvents(ctx context.Context, events []DomainEvent) {
	span := trace.SpanFromContext(ensureContext(ctx))
	if !span.IsRecording() {
		return
	}

	for _, event := range events {
		name := strings.TrimSpace(event.Name)
		if name == "" {
			continue
		}

		attrs := make([]attribute.KeyValue, 0, len(event.Attributes))
		for _, key := range sortedKeys(event.Attributes) {
			attr, ok := toEventAttribute(key, event.Attributes[key])
			if ok {
				attrs = append(attrs, attr)
			}
		}

		opts := make([]trace.EventOption, 0, 2)
		if len(attrs) > 0 {
			opts = append(opts, trace.WithAttributes(attrs...))
		}
		if !event.OccurredAt.IsZero() {
			opts = append(opts, trace.WithTimestamp(event.OccurredAt))
		}

		span.AddEvent(name, opts...)
	}
}

func ensureContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func sanitizeName(name, fallback string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fallback
	}
	return trimmed
}

func recordSpanError(span trace.Span, err error, withStackTrace bool) {
	if err == nil {
		return
	}

	errType := errorType(err)
	span.SetAttributes(semconv.ErrorTypeKey.String(errType))
	if withStackTrace {
		span.RecordError(err, trace.WithStackTrace(true))
	} else {
		span.RecordError(err)
	}
	span.SetStatus(codes.Error, errType)
}

func errorType(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%T", err)
}

func panicAsError(recovered any) error {
	if err, ok := recovered.(error); ok {
		return err
	}
	return fmt.Errorf("panic: %v", recovered)
}

func sortedKeys(values map[string]any) []string {
	if len(values) == 0 {
		return nil
	}

	keys := make([]string, 0, len(values))
	for key := range values {
		if strings.TrimSpace(key) != "" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

func toEventAttribute(key string, value any) (attribute.KeyValue, bool) {
	name := strings.TrimSpace(key)
	if name == "" || value == nil {
		return attribute.KeyValue{}, false
	}

	switch v := value.(type) {
	case string:
		return attribute.String(name, v), true
	case bool:
		return attribute.Bool(name, v), true
	case int:
		return attribute.Int(name, v), true
	case int8:
		return attribute.Int64(name, int64(v)), true
	case int16:
		return attribute.Int64(name, int64(v)), true
	case int32:
		return attribute.Int64(name, int64(v)), true
	case int64:
		return attribute.Int64(name, v), true
	case uint:
		return attribute.Int64(name, int64(v)), true
	case uint8:
		return attribute.Int64(name, int64(v)), true
	case uint16:
		return attribute.Int64(name, int64(v)), true
	case uint32:
		return attribute.Int64(name, int64(v)), true
	case uint64:
		if v > uint64(^uint64(0)>>1) {
			return attribute.String(name, fmt.Sprintf("%d", v)), true
		}
		return attribute.Int64(name, int64(v)), true
	case float32:
		return attribute.Float64(name, float64(v)), true
	case float64:
		return attribute.Float64(name, v), true
	case []string:
		return attribute.StringSlice(name, v), true
	case []bool:
		return attribute.BoolSlice(name, v), true
	case []int:
		return attribute.IntSlice(name, v), true
	case []int64:
		return attribute.Int64Slice(name, v), true
	case []float64:
		return attribute.Float64Slice(name, v), true
	case time.Time:
		return attribute.String(name, v.UTC().Format(time.RFC3339Nano)), true
	case fmt.Stringer:
		return attribute.String(name, v.String()), true
	default:
		return attribute.String(name, fmt.Sprint(v)), true
	}
}
