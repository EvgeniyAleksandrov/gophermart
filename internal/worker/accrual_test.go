package worker_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/EvgeniyAleksandrov/gophermart/internal/client/accrual"
	"github.com/EvgeniyAleksandrov/gophermart/internal/interfaces/mock"
	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry/strategy"
	"github.com/EvgeniyAleksandrov/gophermart/internal/worker"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
)

func TestAccrualQueue(t *testing.T) {
	for name, tc := range map[string]struct {
		empty      bool
		pendingErr error
		processErr error
	}{
		"processes orders": {},
		"empty still waits": {
			empty: true,
		},
		"pending failure recovers": {
			pendingErr: errors.New("DB failed"),
		},
		"external failure continues": {
			processErr: model.ErrAccrualUnavailable,
		},
		"204 continues": {
			processErr: model.ErrAccrualNotRegistered,
		},
		"invalid response continues": {
			processErr: model.ErrAccrualInvalidResponse,
		},
		"persistence failure aborts pass": {
			processErr: &service.PersistenceError{Err: errors.New("DB failed")},
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				processor := NewMockProcessor(gomock.NewController(t))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				started := time.Now()
				orders := []model.Order{{ID: 1}, {ID: 2}}
				if tc.empty {
					orders = nil
				}
				var persistence *service.PersistenceError
				if errors.As(tc.processErr, &persistence) {
					orders = orders[:1]
				}

				processor.EXPECT().Pending(ctx).
					DoAndReturn(func(context.Context) ([]model.Order, error) {
						require.Zero(t, time.Since(started), "first pass must start immediately")
						return orders, tc.pendingErr
					})
				if !tc.empty && tc.pendingErr == nil {
					processor.EXPECT().Process(gomock.Any(), orders[0]).Return(tc.processErr)
					if !errors.As(tc.processErr, &persistence) {
						processor.EXPECT().Process(gomock.Any(), orders[1]).Return(nil)
					}
				}

				processor.EXPECT().Pending(ctx).
					DoAndReturn(func(context.Context) ([]model.Order, error) {
						require.Equal(
							t,
							time.Second,
							time.Since(started),
							"next pass follows the poll interval",
						)
						cancel()
						return nil, nil
					})
				require.NoError(t, worker.NewAccrual(processor, zap.NewNop()).Run(ctx))
			})
		})
	}
}

func TestAccrualWorkerPool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		processor := NewMockProcessor(gomock.NewController(t))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		orders := []model.Order{{ID: 1}, {ID: 2}, {ID: 3}, {ID: 4}, {ID: 5}, {ID: 6}}
		started := time.Now()
		startedOrders := make(chan int64, len(orders))
		release := make(chan struct{}, len(orders))
		secondPending := make(chan struct{})
		var active atomic.Int64
		var maxActive atomic.Int64

		processor.EXPECT().Pending(ctx).Return(orders, nil)
		processor.EXPECT().Process(gomock.Any(), gomock.Any()).Times(len(orders)).
			DoAndReturn(func(callCtx context.Context, order model.Order) error {
				current := active.Add(1)
				for {
					maximum := maxActive.Load()
					if current <= maximum || maxActive.CompareAndSwap(maximum, current) {
						break
					}
				}
				startedOrders <- order.ID
				select {
				case <-callCtx.Done():
					active.Add(-1)
					return callCtx.Err()
				case <-release:
					active.Add(-1)
					return nil
				}
			})
		processor.EXPECT().Pending(ctx).DoAndReturn(func(context.Context) ([]model.Order, error) {
			require.Equal(t, time.Second, time.Since(started))
			close(secondPending)
			cancel()
			return nil, nil
		})

		done := make(chan error, 1)
		go func() { done <- worker.NewAccrual(processor, zap.NewNop()).Run(ctx) }()
		var first []int64
		for range 5 {
			first = append(first, <-startedOrders)
		}
		require.ElementsMatch(t, []int64{1, 2, 3, 4, 5}, first)
		synctest.Wait()
		select {
		case orderID := <-startedOrders:
			t.Fatalf("sixth order started before a worker became available: %d", orderID)
		default:
		}
		select {
		case <-secondPending:
			t.Fatal("next pass overlapped active processing")
		default:
		}

		for range 5 {
			release <- struct{}{}
		}
		require.Equal(t, int64(6), <-startedOrders)
		synctest.Wait()
		select {
		case <-secondPending:
			t.Fatal("next pass overlapped the sixth order")
		default:
		}

		release <- struct{}{}
		require.NoError(t, <-done)
		require.Equal(t, int64(5), maxActive.Load())
	})
}

func TestAccrualStopsDispatch(t *testing.T) {
	for name, persistence := range map[string]bool{
		"persistence failure":      true,
		"application cancellation": false,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				processor := NewMockProcessor(gomock.NewController(t))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				orders := []model.Order{{ID: 1}, {ID: 2}, {ID: 3}, {ID: 4}, {ID: 5}, {ID: 6}, {ID: 7}}
				started := time.Now()
				startedOrders := make(chan int64, len(orders))
				fail := make(chan struct{})

				processor.EXPECT().Pending(ctx).Return(orders, nil)
				processor.EXPECT().Process(gomock.Any(), gomock.Any()).Times(5).
					DoAndReturn(func(callCtx context.Context, order model.Order) error {
						startedOrders <- order.ID
						if persistence && order.ID == 1 {
							<-fail
							return &service.PersistenceError{Err: errors.New("DB failed")}
						}
						<-callCtx.Done()
						return callCtx.Err()
					})
				if persistence {
					processor.EXPECT().Pending(ctx).DoAndReturn(func(context.Context) ([]model.Order, error) {
						require.Equal(t, time.Second, time.Since(started))
						cancel()
						return nil, nil
					})
				}

				done := make(chan error, 1)
				go func() { done <- worker.NewAccrual(processor, zap.NewNop()).Run(ctx) }()
				var first []int64
				for range 5 {
					first = append(first, <-startedOrders)
				}
				require.ElementsMatch(t, []int64{1, 2, 3, 4, 5}, first)
				if persistence {
					close(fail)
				} else {
					cancel()
				}
				require.NoError(t, <-done)
				select {
				case orderID := <-startedOrders:
					t.Fatalf("order dispatched after cancellation: %d", orderID)
				default:
				}
			})
		})
	}
}

func TestAccrualExternalFailureDoesNotCancelPool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		processor := NewMockProcessor(gomock.NewController(t))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		orders := []model.Order{{ID: 1}, {ID: 2}}
		started := time.Now()
		startedOrders := make(chan int64, len(orders))
		failFirst := make(chan struct{})
		releaseSecond := make(chan struct{})
		secondResult := make(chan error, 1)

		processor.EXPECT().Pending(ctx).Return(orders, nil)
		processor.EXPECT().Process(gomock.Any(), orders[0]).
			DoAndReturn(func(context.Context, model.Order) error {
				startedOrders <- orders[0].ID
				<-failFirst
				return model.ErrAccrualUnavailable
			})
		processor.EXPECT().Process(gomock.Any(), orders[1]).
			DoAndReturn(func(callCtx context.Context, _ model.Order) error {
				startedOrders <- orders[1].ID
				select {
				case <-callCtx.Done():
					secondResult <- callCtx.Err()
					return callCtx.Err()
				case <-releaseSecond:
					secondResult <- nil
					return nil
				}
			})
		processor.EXPECT().Pending(ctx).DoAndReturn(func(context.Context) ([]model.Order, error) {
			require.Equal(t, time.Second, time.Since(started))
			cancel()
			return nil, nil
		})

		done := make(chan error, 1)
		go func() { done <- worker.NewAccrual(processor, zap.NewNop()).Run(ctx) }()
		var first []int64
		for range orders {
			first = append(first, <-startedOrders)
		}
		require.ElementsMatch(t, []int64{1, 2}, first)
		close(failFirst)
		synctest.Wait()
		select {
		case err := <-secondResult:
			t.Fatalf("external failure canceled another order: %v", err)
		default:
		}

		close(releaseSecond)
		require.NoError(t, <-secondResult)
		require.NoError(t, <-done)
	})
}

func TestAccrualCancellation(t *testing.T) {
	for name, tc := range map[string]struct {
		before        bool
		duringRequest bool
	}{
		"before startup": {
			before: true,
		},
		"during request": {
			duringRequest: true,
		},
		"during poll wait": {},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				processor := NewMockProcessor(gomock.NewController(t))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				order := model.Order{ID: 1}

				switch {
				case tc.before:
					cancel()
				case tc.duringRequest:
					processor.EXPECT().Pending(ctx).Return([]model.Order{order}, nil)
					processor.EXPECT().Process(gomock.Any(), order).
						DoAndReturn(func(context.Context, model.Order) error { cancel(); return ctx.Err() })
				default:
					processor.EXPECT().Pending(ctx).Return(nil, nil)
				}

				done := make(chan error, 1)
				go func() { done <- worker.NewAccrual(processor, zap.NewNop()).Run(ctx) }()
				synctest.Wait()
				cancel()
				require.NoError(t, <-done)
			})
		})
	}
}

type accrualHTTPDoerFunc func(*http.Request) (*http.Response, error)

func (f accrualHTTPDoerFunc) Do(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestAccrualRateLimitCoordinatesWorkerPool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		storage := mock.NewMockDBStorage(ctrl)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		orders := []model.Order{{ID: 1, UserID: 7, Number: "18"}, {ID: 2, UserID: 7, Number: "26"}}
		storage.EXPECT().ListPending(ctx).Return(orders, nil)
		var saved atomic.Int64
		for _, order := range orders {
			storage.EXPECT().ApplyAccrual(
				gomock.Any(),
				order.ID,
				order.UserID,
				model.AccrualResult{Number: order.Number, Status: model.AccrualProcessed},
			).DoAndReturn(func(context.Context, int64, int64, model.AccrualResult) error {
				if saved.Add(1) == int64(len(orders)) {
					cancel()
				}
				return nil
			})
		}

		type attempt struct {
			number string
			at     time.Duration
		}
		var mu sync.Mutex
		var attempts []attempt
		started := time.Now()
		initialStarted := make(chan string, len(orders))
		releaseInitial := make(chan struct{})
		doer := accrualHTTPDoerFunc(func(r *http.Request) (*http.Response, error) {
			number := strings.TrimPrefix(r.URL.Path, "/api/orders/")
			mu.Lock()
			attempts = append(attempts, attempt{number: number, at: time.Since(started)})
			initial := len(attempts) <= len(orders)
			mu.Unlock()
			if initial {
				initialStarted <- number
				<-releaseInitial
				if number == "26" {
					time.Sleep(10 * time.Second)
				}
				return &http.Response{
					StatusCode: 429,
					Header:     http.Header{"Retry-After": []string{"60"}},
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			}

			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(
					fmt.Sprintf(`{"order":%q,"status":"PROCESSED"}`, number),
				)),
			}, nil
		})

		client := accrual.NewClient("http://accrual.test", doer, retry.NewRetryer(strategy.NewRateLimit()), zap.NewNop())
		processor := service.NewAccrual(storage, client)
		done := make(chan error, 1)
		go func() { done <- worker.NewAccrual(processor, zap.NewNop()).Run(ctx) }()
		var first []string
		for range orders {
			first = append(first, <-initialStarted)
		}
		require.ElementsMatch(t, []string{"18", "26"}, first)
		close(releaseInitial)

		time.Sleep(59 * time.Second)
		mu.Lock()
		require.ElementsMatch(t, []attempt{{number: "18", at: 0}, {number: "26", at: 0}}, attempts)
		mu.Unlock()

		time.Sleep(11 * time.Second)
		require.NoError(t, <-done)
		mu.Lock()
		require.ElementsMatch(t, []attempt{
			{number: "18", at: 0},
			{number: "26", at: 0},
			{number: "18", at: 70 * time.Second},
			{number: "26", at: 70 * time.Second},
		}, attempts)
		mu.Unlock()
	})
}
