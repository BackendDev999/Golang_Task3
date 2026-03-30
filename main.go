package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"order-assesment-task03/observability"
)

type order struct {
	ID         string
	AccountID  string
	TotalCents int64
	Status     string
}

type createOrderRequest struct {
	OrderID      string
	AccountID    string
	CustomerTier string
	TotalCents   int64
}

type createOrderResponse struct {
	OrderID string
	Status  string
}

type inMemoryOrderRepository struct {
	orders map[string]*order
}

func (r *inMemoryOrderRepository) Retrieve(_ context.Context, id string) (*order, error) {
	stored, ok := r.orders[id]
	if !ok {
		return nil, fmt.Errorf("order %s: %w", id, errOrderNotFound)
	}

	copy := *stored
	return &copy, nil
}

func (r *inMemoryOrderRepository) Update(_ context.Context, entity *order) error {
	if entity == nil {
		return errors.New("nil order")
	}

	copy := *entity
	r.orders[entity.ID] = &copy
	return nil
}

type createOrderUseCase struct {
	repo observability.Repository[order]
}

func (uc *createOrderUseCase) Execute(ctx context.Context, req createOrderRequest) (createOrderResponse, error) {
	if strings.TrimSpace(req.OrderID) == "" {
		return createOrderResponse{}, errors.New("order id is required")
	}
	if strings.TrimSpace(req.AccountID) == "" {
		return createOrderResponse{}, errors.New("account id is required")
	}
	if req.TotalCents < 0 {
		return createOrderResponse{}, errors.New("total cents must be non-negative")
	}

	entity := &order{
		ID:         req.OrderID,
		AccountID:  req.AccountID,
		TotalCents: req.TotalCents,
		Status:     "pending",
	}

	if err := uc.repo.Update(ctx, entity); err != nil {
		return createOrderResponse{}, err
	}

	observability.RecordDomainEvents(ctx, []observability.DomainEvent{
		{
			Name: "order.created",
			Attributes: map[string]any{
				"order.id":      entity.ID,
				"order.status":  entity.Status,
				"customer.tier": req.CustomerTier,
				"order.total":   entity.TotalCents,
				"account.id":    entity.AccountID,
			},
			OccurredAt: time.Now().UTC(),
		},
	})

	return createOrderResponse{
		OrderID: entity.ID,
		Status:  entity.Status,
	}, nil
}

var errOrderNotFound = errors.New("order not found")

func main() {
	ctx := context.Background()
	logger := observability.NewLogger("order-service")

	repo := &inMemoryOrderRepository{
		orders: make(map[string]*order),
	}
	instrumentedRepo := observability.NewTracedRepository(
		observability.NewMetricsRepository(repo, observability.RepoOperationDuration),
		"order",
	)

	realUseCase := &createOrderUseCase{repo: instrumentedRepo}
	instrumentedUseCase := observability.NewTracedUseCase(
		observability.NewLoggedUseCase(
			observability.NewMetricsUseCase(
				realUseCase,
				observability.OrdersCreatedTotal,
				observability.OrderProcessingDuration,
				"CreateOrder",
				observability.WithTierExtractor(func(req createOrderRequest) string {
					return req.CustomerTier
				}),
			),
			logger,
			"CreateOrder",
		),
		"CreateOrder",
	)

	resp, err := instrumentedUseCase.Execute(ctx, createOrderRequest{
		OrderID:      "ord-100",
		AccountID:    "acct-200",
		CustomerTier: "premium",
		TotalCents:   4200,
	})
	if err != nil {
		fmt.Printf("create order failed: %v\n", err)
		return
	}

	fmt.Printf("created order %s with status %s\n", resp.OrderID, resp.Status)
}
