package observability

import (
	"context"
	"log/slog"
	"net/mail"
	"os"
	"runtime/debug"
	"strings"
	"time"
)

const redactedValue = "[REDACTED]"

var sensitiveFields = map[string]bool{
	"address":        true,
	"api_key":        true,
	"authorization":  true,
	"card_number":    true,
	"cookie":         true,
	"cvc":            true,
	"cvv":            true,
	"dob":            true,
	"email":          true,
	"first_name":     true,
	"iban":           true,
	"last_name":      true,
	"password":       true,
	"phone":          true,
	"routing_number": true,
	"secret":         true,
	"session":        true,
	"set_cookie":     true,
	"ssn":            true,
	"tax_id":         true,
	"token":          true,
}

var sensitiveFieldFragments = []string{
	"address",
	"auth",
	"birth",
	"card",
	"cookie",
	"cvc",
	"cvv",
	"email",
	"iban",
	"password",
	"phone",
	"secret",
	"session",
	"ssn",
	"tax",
	"token",
}

// RedactingHandler wraps an slog.Handler and redacts sensitive fields.
type RedactingHandler struct {
	inner slog.Handler
}

// NewRedactingHandler creates a handler that redacts PII fields.
func NewRedactingHandler(inner slog.Handler) *RedactingHandler {
	if inner == nil {
		inner = slog.NewJSONHandler(os.Stdout, nil)
	}
	return &RedactingHandler{inner: inner}
}

func (h *RedactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *RedactingHandler) Handle(ctx context.Context, record slog.Record) error {
	redacted := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	record.Attrs(func(a slog.Attr) bool {
		redacted.AddAttrs(h.redactAttr(a))
		return true
	})
	return h.inner.Handle(ctx, redacted)
}

func (h *RedactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	redactedAttrs := make([]slog.Attr, len(attrs))
	for i, attr := range attrs {
		redactedAttrs[i] = h.redactAttr(attr)
	}
	return &RedactingHandler{inner: h.inner.WithAttrs(redactedAttrs)}
}

func (h *RedactingHandler) WithGroup(name string) slog.Handler {
	return &RedactingHandler{inner: h.inner.WithGroup(name)}
}

func (h *RedactingHandler) redactAttr(attr slog.Attr) slog.Attr {
	attr.Value = attr.Value.Resolve()

	if isSensitiveKey(attr.Key) {
		return slog.Attr{
			Key:   attr.Key,
			Value: redactValue(attr.Key, attr.Value),
		}
	}

	if attr.Value.Kind() == slog.KindGroup {
		group := attr.Value.Group()
		redactedGroup := make([]slog.Attr, 0, len(group))
		for _, nested := range group {
			redactedGroup = append(redactedGroup, h.redactAttr(nested))
		}
		args := make([]any, 0, len(redactedGroup))
		for _, nested := range redactedGroup {
			args = append(args, nested)
		}
		return slog.Group(attr.Key, args...)
	}

	if attr.Value.Kind() == slog.KindString {
		if masked, ok := maskDerivedSensitiveString(attr.Value.String()); ok {
			return slog.String(attr.Key, masked)
		}
	}

	return attr
}

// NewLogger creates a structured logger with PII redaction enabled.
func NewLogger(serviceName string) *slog.Logger {
	jsonHandler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level:     slog.LevelInfo,
		AddSource: true,
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if attr.Key == slog.TimeKey {
				if timestamp, ok := attr.Value.Any().(time.Time); ok {
					return slog.String(slog.TimeKey, timestamp.UTC().Format(time.RFC3339Nano))
				}
			}
			return attr
		},
	})

	return slog.New(NewRedactingHandler(jsonHandler)).With(
		slog.String("service", sanitizeName(serviceName, "order-service")),
	)
}

// LogWithTrace returns a logger enriched with trace context from ctx.
func LogWithTrace(logger *slog.Logger, ctx context.Context) *slog.Logger {
	if logger == nil {
		logger = slog.Default()
	}

	traceID := TraceIDFromContext(ctx)
	spanID := SpanIDFromContext(ctx)
	if traceID == "" {
		return logger
	}

	if spanID == "" {
		return logger.With(slog.String("trace_id", traceID))
	}

	return logger.With(
		slog.String("trace_id", traceID),
		slog.String("span_id", spanID),
	)
}

// LoggingUseCaseDecorator wraps a use case with structured logging.
type LoggingUseCaseDecorator[Req any, Res any] struct {
	inner  UseCaseExecutor[Req, Res]
	logger *slog.Logger
	name   string
	clock  Clock
}

// NewLoggedUseCase creates a logging decorator for a use case.
func NewLoggedUseCase[Req any, Res any](
	inner UseCaseExecutor[Req, Res],
	logger *slog.Logger,
	name string,
) *LoggingUseCaseDecorator[Req, Res] {
	if logger == nil {
		logger = slog.Default()
	}

	return &LoggingUseCaseDecorator[Req, Res]{
		inner:  inner,
		logger: logger,
		name:   sanitizeName(name, "execute"),
		clock:  RealClock{},
	}
}

func (l *LoggingUseCaseDecorator[Req, Res]) Execute(ctx context.Context, req Req) (res Res, err error) {
	ctx = ensureContext(ctx)

	log := LogWithTrace(l.logger, ctx).With(
		slog.String("component", "usecase"),
		slog.String("use_case", l.name),
	)
	startedAt := l.clock.Now()

	log.InfoContext(ctx, "use_case.start")

	defer func() {
		durationMs := l.clock.Now().Sub(startedAt).Milliseconds()

		if recovered := recover(); recovered != nil {
			panicErr := panicAsError(recovered)
			log.ErrorContext(ctx, "use_case.panic",
				slog.Int64("duration_ms", durationMs),
				slog.String("error", panicErr.Error()),
				slog.String("error_type", errorType(panicErr)),
				slog.String("stack", string(debug.Stack())),
			)
			panic(recovered)
		}

		if err != nil {
			log.ErrorContext(ctx, "use_case.error",
				slog.Int64("duration_ms", durationMs),
				slog.String("error", err.Error()),
				slog.String("error_type", errorType(err)),
			)
			return
		}

		log.InfoContext(ctx, "use_case.complete",
			slog.Int64("duration_ms", durationMs),
		)
	}()

	if l.inner == nil {
		err = errNilUseCaseExecutor
		return res, err
	}

	return l.inner.Execute(ctx, req)
}

// Email is a string type that redacts itself when logged.
type Email string

// LogValue implements slog.LogValuer, redacting the email in logs.
func (e Email) LogValue() slog.Value {
	return slog.StringValue(maskEmail(string(e)))
}

// Phone is a string type that redacts itself when logged.
type Phone string

// LogValue implements slog.LogValuer, redacting the phone number in logs.
func (p Phone) LogValue() slog.Value {
	return slog.StringValue(maskPhone(string(p)))
}

func isSensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.ReplaceAll(normalized, "-", "_")

	if sensitiveFields[normalized] {
		return true
	}

	for _, fragment := range sensitiveFieldFragments {
		if strings.Contains(normalized, fragment) {
			return true
		}
	}

	return false
}

func redactValue(key string, value slog.Value) slog.Value {
	if value.Kind() == slog.KindString {
		raw := value.String()

		switch {
		case strings.Contains(strings.ToLower(key), "email") || looksLikeEmail(raw):
			return slog.StringValue(maskEmail(raw))
		case strings.Contains(strings.ToLower(key), "phone"):
			return slog.StringValue(maskPhone(raw))
		case strings.Contains(strings.ToLower(key), "card") || looksLikeCardNumber(raw):
			return slog.StringValue(maskCardNumber(raw))
		case strings.Contains(strings.ToLower(key), "auth") || strings.Contains(strings.ToLower(key), "token"):
			return slog.StringValue(maskToken(raw))
		}
	}

	return slog.StringValue(redactedValue)
}

func maskDerivedSensitiveString(value string) (string, bool) {
	switch {
	case looksLikeEmail(value):
		return maskEmail(value), true
	case looksLikeCardNumber(value):
		return maskCardNumber(value), true
	default:
		return "", false
	}
}

func maskEmail(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}

	if parsed, err := mail.ParseAddress(trimmed); err == nil {
		trimmed = parsed.Address
	}

	parts := strings.SplitN(trimmed, "@", 2)
	if len(parts) != 2 || parts[0] == "" {
		return redactedValue
	}

	return parts[0][:1] + "***@" + parts[1]
}

func maskPhone(value string) string {
	digits := digitsOnly(value)
	if len(digits) < 4 {
		return redactedValue
	}

	return strings.Repeat("*", len(digits)-4) + digits[len(digits)-4:]
}

func maskCardNumber(value string) string {
	digits := digitsOnly(value)
	if len(digits) < 4 {
		return redactedValue
	}

	return strings.Repeat("*", len(digits)-4) + digits[len(digits)-4:]
}

func maskToken(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return redactedValue
	}

	if strings.HasPrefix(strings.ToLower(trimmed), "bearer ") {
		return "Bearer " + redactedValue
	}

	return redactedValue
}

func looksLikeEmail(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || !strings.Contains(trimmed, "@") {
		return false
	}

	if _, err := mail.ParseAddress(trimmed); err == nil {
		return true
	}

	parts := strings.SplitN(trimmed, "@", 2)
	return len(parts) == 2 && parts[0] != "" && strings.Contains(parts[1], ".")
}

func looksLikeCardNumber(value string) bool {
	digits := digitsOnly(value)
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	return passesLuhn(digits)
}

func digitsOnly(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		if r >= '0' && r <= '9' {
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

func passesLuhn(digits string) bool {
	sum := 0
	double := false

	for i := len(digits) - 1; i >= 0; i-- {
		n := int(digits[i] - '0')
		if double {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		double = !double
	}

	return sum > 0 && sum%10 == 0
}
