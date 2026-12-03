package strategy_test

import (
	"errors"
	"testing"
	"time"

	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry/strategy"
	"github.com/stretchr/testify/require"
)

type compositeStrategyFunc func(int, error) (time.Duration, bool)

func (f compositeStrategyFunc) Next(failedAttempt int, err error) (time.Duration, bool) {
	return f(failedAttempt, err)
}

func TestCompositeUsesFirstPermissionInOrder(t *testing.T) {
	failure := errors.New("request failed")
	var calls []string
	first := compositeStrategyFunc(func(attempt int, err error) (time.Duration, bool) {
		calls = append(calls, "first")
		require.Equal(t, 2, attempt)
		require.Same(t, failure, err)
		return time.Second, false
	})
	second := compositeStrategyFunc(func(attempt int, err error) (time.Duration, bool) {
		calls = append(calls, "second")
		require.Equal(t, 2, attempt)
		require.Same(t, failure, err)
		return 2 * time.Second, true
	})
	third := compositeStrategyFunc(func(int, error) (time.Duration, bool) {
		t.Fatal("strategy after first permission must not be called")
		return 0, false
	})

	delay, again := strategy.NewComposite(first, second, third).Next(2, failure)
	require.True(t, again)
	require.Equal(t, 2*time.Second, delay)
	require.Equal(t, []string{"first", "second"}, calls)
}

func TestCompositePriority(t *testing.T) {
	first := compositeStrategyFunc(func(int, error) (time.Duration, bool) {
		return time.Second, true
	})
	second := compositeStrategyFunc(func(int, error) (time.Duration, bool) {
		t.Fatal("lower-priority strategy must not be called")
		return 0, false
	})

	delay, again := strategy.NewComposite(first, second).Next(1, errors.New("request failed"))
	require.True(t, again)
	require.Equal(t, time.Second, delay)
}

func TestCompositeRefusesWithoutPermission(t *testing.T) {
	refuse := compositeStrategyFunc(func(int, error) (time.Duration, bool) {
		return time.Hour, false
	})

	for name, composite := range map[string]*strategy.Composite{
		"empty":      strategy.NewComposite(),
		"all refuse": strategy.NewComposite(refuse, refuse),
	} {
		t.Run(name, func(t *testing.T) {
			delay, again := composite.Next(1, errors.New("request failed"))
			require.False(t, again)
			require.Zero(t, delay)
		})
	}
}

func TestCompositeCopiesStrategies(t *testing.T) {
	original := compositeStrategyFunc(func(int, error) (time.Duration, bool) {
		return time.Second, true
	})
	strategies := []retry.Strategy{original}
	composite := strategy.NewComposite(strategies...)
	strategies[0] = compositeStrategyFunc(func(int, error) (time.Duration, bool) {
		t.Fatal("composite must retain the original strategy")
		return 0, false
	})

	delay, again := composite.Next(1, errors.New("request failed"))
	require.True(t, again)
	require.Equal(t, time.Second, delay)
}
