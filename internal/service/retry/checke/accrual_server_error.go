package checke

import (
	"errors"

	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
)

type AccrualServerError struct {
}

func NewAccrualServerError() *AccrualServerError { return &AccrualServerError{} }

func (s *AccrualServerError) Matches(err error) bool {
	return errors.Is(err, model.ErrAccrualServerError)
}
