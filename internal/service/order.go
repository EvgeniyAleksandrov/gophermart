package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/EvgeniyAleksandrov/gophermart/internal/interfaces"
	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
)

type Order struct {
	storage   interfaces.DBStorage
	validator OrderNumberChecker
}

func NewOrder(storage interfaces.DBStorage, validator OrderNumberChecker) *Order {
	return &Order{
		storage:   storage,
		validator: validator,
	}
}

func (s *Order) Upload(ctx context.Context, userID int64, rawNumber string) (bool, error) {
	if userID <= 0 {
		return false, model.ErrUserNotFound
	}

	number := strings.TrimSpace(rawNumber)
	if err := s.validator.Validate(number); err != nil {
		return false, fmt.Errorf("validate order number: %w", err)
	}

	created, err := s.storage.AddOrder(ctx, userID, number)
	if err != nil {
		return false, fmt.Errorf("upload order: %w", err)
	}

	return created, nil
}

func (s *Order) List(ctx context.Context, userID int64) ([]model.Order, error) {
	if userID <= 0 {
		return nil, model.ErrUserNotFound
	}

	orders, err := s.storage.ListOrdersByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list user orders: %w", err)
	}

	return orders, nil
}
