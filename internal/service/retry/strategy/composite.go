package strategy

import (
	"time"

	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry"
)

type Composite struct {
	strategies []retry.Strategy
}

func NewComposite(strategies ...retry.Strategy) *Composite {
	return &Composite{strategies: append([]retry.Strategy(nil), strategies...)}
}

func (s *Composite) Next(failedAttempt int, err error) (time.Duration, bool) {
	for _, strategy := range s.strategies {
		if delay, again := strategy.Next(failedAttempt, err); again {
			return delay, true
		}
	}

	return 0, false
}
