package service

import (
	"context"
	"fmt"

	"github.com/EvgeniyAleksandrov/gophermart/internal/interfaces"
	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
)

type Balance struct {
	storage interfaces.DBStorage
}

func NewBalance(storage interfaces.DBStorage) *Balance { return &Balance{storage: storage} }

func (s *Balance) Get(ctx context.Context, userID int64) (model.Balance, error) {
	if userID <= 0 {
		return model.Balance{}, model.ErrUserNotFound
	}

	balance, err := s.storage.GetBalance(ctx, userID)
	if err != nil {
		return model.Balance{}, fmt.Errorf("get user balance: %w", err)
	}

	return balance, nil
}
