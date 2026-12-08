//go:generate go run go.uber.org/mock/mockgen@v0.6.0 -source=accrual.go -destination=accrual_mock_test.go -package=worker_test

// Package worker processes unfinished orders with a fixed worker pool until shutdown.
package worker

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/EvgeniyAleksandrov/gophermart/internal/interfaces"
	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service"
)

const (
	pollInterval       = time.Second
	accrualWorkerCount = 5
)

type Processor interface {
	Pending(context.Context) ([]model.Order, error)
	Process(context.Context, model.Order) error
}

// Accrual runs a fixed worker pool for each pending-order pass.
type Accrual struct {
	processor Processor
	logger    interfaces.Logger
}

func NewAccrual(processor Processor, logger interfaces.Logger) *Accrual {
	return &Accrual{processor: processor, logger: logger}
}

func (w *Accrual) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		if err := w.pass(ctx); err != nil && ctx.Err() == nil {
			w.logger.Error("accrual database operation failed")
		}

		if ctx.Err() != nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pollInterval):
		}
	}

	return nil
}

func (w *Accrual) pass(ctx context.Context) error {
	orders, err := w.processor.Pending(ctx)
	if err != nil {
		return err
	}

	passCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan model.Order, accrualWorkerCount)
	failures := make(chan error, 1)

	workers := w.startWorkers(passCtx, jobs, failures, cancel)
	dispatchOrders(passCtx, jobs, orders)
	close(jobs)
	workers.Wait()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case err := <-failures:
		return err
	default:
		return nil
	}
}

func (w *Accrual) startWorkers(
	ctx context.Context,
	jobs <-chan model.Order,
	failures chan<- error,
	cancel context.CancelFunc,
) *sync.WaitGroup {
	var workers sync.WaitGroup
	workers.Add(accrualWorkerCount)
	for range accrualWorkerCount {
		go func() {
			defer workers.Done()
			w.runWorker(ctx, jobs, failures, cancel)
		}()
	}

	return &workers
}

func (w *Accrual) runWorker(
	ctx context.Context,
	jobs <-chan model.Order,
	failures chan<- error,
	cancel context.CancelFunc,
) {
	for {
		select {
		case <-ctx.Done():
			return
		case order, ok := <-jobs:
			if !ok || ctx.Err() != nil {
				return
			}
			if !w.processOrder(ctx, order, failures, cancel) {
				return
			}
		}
	}
}

func (w *Accrual) processOrder(
	ctx context.Context,
	order model.Order,
	failures chan<- error,
	cancel context.CancelFunc,
) bool {
	err := w.processor.Process(ctx, order)
	if ctx.Err() != nil {
		return false
	}

	var persistence *service.PersistenceError
	if errors.As(err, &persistence) {
		select {
		case failures <- err:
		default:
		}
		cancel()
		return false
	}

	if err != nil {
		w.logger.Warn("accrual request failed; order retained")
	}
	return true
}

func dispatchOrders(ctx context.Context, jobs chan<- model.Order, orders []model.Order) {
	for _, order := range orders {
		select {
		case <-ctx.Done():
			return
		case jobs <- order:
		}
	}
}
