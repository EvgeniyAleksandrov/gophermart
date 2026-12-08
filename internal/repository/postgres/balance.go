package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
)

const selectBalanceByUserQuery = `
SELECT b.current, b.withdrawn
FROM public.gophermart_users AS u
LEFT JOIN public.gophermart_balances AS b
    ON b.user_id = u.id
WHERE u.id = $1`

func (s *DBStorage) GetBalance(ctx context.Context, userID int64) (model.Balance, error) {
	var result model.Balance
	err := s.retryer.Do(ctx, func() error {
		var err error
		result, err = s.getBalance(ctx, userID)
		return err
	})
	if err != nil {
		return model.Balance{}, err
	}

	return result, nil
}

func (s *DBStorage) getBalance(ctx context.Context, userID int64) (model.Balance, error) {
	var current, withdrawn sql.NullInt64
	err := s.db.QueryRowContext(
		ctx,
		selectBalanceByUserQuery,
		userID,
	).Scan(&current, &withdrawn)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Balance{}, model.ErrUserNotFound
	}

	if err != nil {
		return model.Balance{}, fmt.Errorf("read balance: %w", err)
	}

	if !current.Valid || !withdrawn.Valid {
		return model.Balance{}, model.ErrBalanceNotFound
	}

	return model.Balance{Current: current.Int64, Withdrawn: withdrawn.Int64}, nil
}
