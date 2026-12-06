package accrual

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRateGateWait(t *testing.T) {
	for name, delay := range map[string]time.Duration{
		"active pause": time.Minute,
		"zero pause":   0,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				gate := &rateGate{}
				started := time.Now()
				gate.Pause(delay)
				require.NoError(t, gate.Wait(context.Background()))
				require.Equal(t, delay, time.Since(started))
			})
		})
	}
}

func TestRateGateDeadlineOnlyExtends(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := &rateGate{}
		started := time.Now()
		gate.Pause(time.Minute)
		done := make(chan error, 1)
		go func() { done <- gate.Wait(context.Background()) }()
		synctest.Wait()

		time.Sleep(10 * time.Second)
		gate.Pause(30 * time.Second)
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("gate ended before the original deadline: %v", err)
		default:
		}

		time.Sleep(20 * time.Second)
		gate.Pause(time.Minute)
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("gate ended before the extended deadline: %v", err)
		default:
		}

		require.NoError(t, <-done)
		require.Equal(t, 90*time.Second, time.Since(started))
	})
}

func TestRateGateCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := &rateGate{}
		gate.Pause(time.Minute)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- gate.Wait(ctx) }()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}
