package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	insertOrderQuery = `
	INSERT INTO public.gophermart_orders (user_id, number)
	VALUES ($1, $2) ON CONFLICT (number) DO NOTHING RETURNING id`

	selectOrderOwnerQuery = `
	SELECT user_id
	FROM public.gophermart_orders
	WHERE number = $1`

	listOrdersByUserQuery = `
	SELECT o.id, o.user_id, o.number, o.status, o.accrual, o.uploaded_at
	FROM public.gophermart_users AS u
	LEFT JOIN public.gophermart_orders AS o
	    ON o.user_id = u.id
	WHERE u.id = $1
	ORDER BY o.uploaded_at DESC, o.id DESC`

	listPendingOrdersQuery = `
	SELECT id, user_id, number, status, accrual, uploaded_at
	FROM public.gophermart_orders
	WHERE status IN ('NEW', 'PROCESSING') ORDER BY id ASC`
)

func (s *DBStorage) AddOrder(ctx context.Context, userID int64, number string) (bool, error) {
	var result bool
	err := s.retryer.Do(ctx, func() error {
		var err error
		result, err = s.addOrder(ctx, userID, number)

		var unknown *OutcomeUnknownError
		if errors.As(err, &unknown) {
			return &retry.PermanentError{Err: err}
		}

		return err
	})
	if err != nil {
		return false, err
	}

	return result, nil
}

func (s *DBStorage) addOrder(ctx context.Context, userID int64, number string) (_ bool, err error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("begin order transaction: %w", err)
	}

	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback order transaction: %w", rollbackErr))
		}
	}()

	var id int64
	err = tx.QueryRowContext(ctx, insertOrderQuery, userID, number).Scan(&id)
	if err == nil {
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("commit order transaction: %w", s.classifyWriteOutcome(err))
		}

		return true, nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		var pgErr *pgconn.PgError
		if errors.As(
			err,
			&pgErr,
		) && pgErr.Code == "23503" && pgErr.ConstraintName == "gophermart_orders_user_fk" {
			return false, fmt.Errorf("add order: %w", model.ErrUserNotFound)
		}

		return false, fmt.Errorf("add order: %w", s.classifyWriteOutcome(err))
	}

	var ownerID int64
	err = tx.QueryRowContext(ctx, selectOrderOwnerQuery, number).Scan(&ownerID)
	if err != nil {
		return false, fmt.Errorf("find existing order owner: %w", err)
	}

	if ownerID != userID {
		return false, model.ErrOrderOwnedByAnotherUser
	}

	return false, nil
}

func (s *DBStorage) ListOrdersByUser(ctx context.Context, userID int64) ([]model.Order, error) {
	var result []model.Order
	err := s.retryer.Do(ctx, func() error {
		var err error
		result, err = s.listOrders(ctx, listOrdersByUserQuery, true, userID)
		return err
	})
	if err != nil {
		return nil, err
	}

	return result, nil
}

func (s *DBStorage) listOrders(
	ctx context.Context,
	query string,
	userScoped bool,
	args ...any,
) ([]model.Order, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}

	defer rows.Close()

	var orders []model.Order
	rowSeen := false

	for rows.Next() {
		rowSeen = true

		var order model.Order
		var accrual sql.NullInt64
		if userScoped {
			var id, userID sql.NullInt64
			var number, status sql.NullString
			var uploadedAt sql.NullTime
			if err := rows.Scan(&id, &userID, &number, &status, &accrual, &uploadedAt); err != nil {
				return nil, errors.Join(fmt.Errorf("scan order: %w", err), rows.Close())
			}

			if !id.Valid {
				continue
			}
			if !userID.Valid || !number.Valid || !status.Valid || !uploadedAt.Valid {
				return nil, errors.Join(errors.New("scan order: unexpected null field"), rows.Close())
			}

			order = model.Order{
				ID:         id.Int64,
				UserID:     userID.Int64,
				Number:     number.String,
				Status:     model.OrderStatus(status.String),
				UploadedAt: uploadedAt.Time,
			}
		} else if err := rows.Scan(
			&order.ID,
			&order.UserID,
			&order.Number,
			&order.Status,
			&accrual,
			&order.UploadedAt,
		); err != nil {
			return nil, errors.Join(fmt.Errorf("scan order: %w", err), rows.Close())
		}

		if accrual.Valid {
			order.Accrual = &accrual.Int64
		}

		orders = append(orders, order)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read orders: %w", err)
	}

	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close orders: %w", err)
	}

	if userScoped && !rowSeen {
		return nil, model.ErrUserNotFound
	}

	return orders, nil
}

func (s *DBStorage) ListPending(ctx context.Context) ([]model.Order, error) {
	var result []model.Order
	err := s.retryer.Do(ctx, func() error {
		var err error
		result, err = s.listOrders(ctx, listPendingOrdersQuery, false)
		return err
	})
	if err != nil {
		return nil, err
	}

	return result, nil
}
