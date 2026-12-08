package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
)

const (
	lockAccrualBalanceQuery = `
	SELECT current
	FROM public.gophermart_balances
	WHERE user_id = $1
	FOR UPDATE`

	accrualUserExistsQuery = `
	SELECT EXISTS (
		SELECT 1
		FROM public.gophermart_users
		WHERE id = $1
	)`

	lockAccrualOrderQuery = `
	SELECT user_id, number, status
	FROM public.gophermart_orders
	WHERE id = $1 FOR UPDATE`

	creditBalanceQuery = `
	UPDATE public.gophermart_balances
	SET current = $1
	WHERE user_id = $2`

	updateAccruedOrderQuery = `
	UPDATE public.gophermart_orders
	SET status = $1, accrual = $2
	WHERE id = $3`
)

func (s *DBStorage) ApplyAccrual(
	ctx context.Context,
	orderID, userID int64,
	result model.AccrualResult,
) error {
	return s.retryer.Do(ctx, func() error {
		return s.applyAccrual(ctx, orderID, userID, result)
	})
}

func (s *DBStorage) applyAccrual(
	ctx context.Context,
	orderID, userID int64,
	result model.AccrualResult,
) (err error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin accrual transaction: %w", err)
	}

	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback accrual: %w", rollbackErr))
		}
	}()

	var current int64
	err = tx.QueryRowContext(
		ctx,
		lockAccrualBalanceQuery,
		userID,
	).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if err := tx.QueryRowContext(
			ctx,
			accrualUserExistsQuery,
			userID,
		).Scan(&exists); err != nil {
			return fmt.Errorf("check accrual user: %w", err)
		}

		if !exists {
			return nil
		}

		return model.ErrBalanceNotFound
	}

	if err != nil {
		return fmt.Errorf("lock balance: %w", err)
	}

	var ownerID int64
	var number string
	var status model.OrderStatus
	err = tx.QueryRowContext(
		ctx,
		lockAccrualOrderQuery,
		orderID,
	).Scan(&ownerID, &number, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("lock order: %w", err)
	}

	if ownerID != userID || number != result.Number {
		return errors.New("apply accrual: order identity mismatch")
	}

	if status == model.OrderStatusInvalid || status == model.OrderStatusProcessed {
		return nil
	}

	var amount any
	next := model.OrderStatusProcessing

	switch result.Status {
	case model.AccrualRegistered, model.AccrualProcessing:
	case model.AccrualInvalid:
		next, amount = model.OrderStatusInvalid, int64(0)
	case model.AccrualProcessed:
		if result.Accrual < 0 || current < 0 || result.Accrual > math.MaxInt64-current {
			return errors.New("apply accrual: balance overflow")
		}

		next, amount = model.OrderStatusProcessed, result.Accrual
		if _, err := tx.ExecContext(
			ctx,
			creditBalanceQuery,
			current+result.Accrual,
			userID,
		); err != nil {
			return fmt.Errorf("credit balance: %w", err)
		}
	default:
		return model.ErrAccrualInvalidResponse
	}

	if _, err := tx.ExecContext(
		ctx,
		updateAccruedOrderQuery,
		next,
		amount,
		orderID,
	); err != nil {
		return fmt.Errorf("update accrued order: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit accrual: %w", s.classifyWriteOutcome(err))
	}

	return nil
}
