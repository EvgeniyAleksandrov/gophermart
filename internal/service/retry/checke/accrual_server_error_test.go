package checke_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry/checke"
	"github.com/stretchr/testify/require"
)

func TestAccrualServerError(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"direct": {
			err:  model.ErrAccrualServerError,
			want: true,
		},
		"wrapped": {
			err:  fmt.Errorf("fetch: %w", model.ErrAccrualServerError),
			want: true,
		},
		"joined": {
			err:  errors.Join(model.ErrAccrualUnavailable, model.ErrAccrualServerError),
			want: true,
		},
		"unrelated": {
			err: model.ErrAccrualUnavailable,
		},
		"nil": {},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, checke.NewAccrualServerError().Matches(tc.err))
		})
	}
}
