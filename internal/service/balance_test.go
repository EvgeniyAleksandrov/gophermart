package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/EvgeniyAleksandrov/gophermart/internal/interfaces/mock"
	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestBalanceGet(t *testing.T) {
	failure := errors.New("database failed")

	for name, tc := range map[string]struct {
		userID     int64
		balanceErr error
		wantErr    error
	}{
		"success": {
			userID: 7,
		},
		"invalid ID": {
			wantErr: model.ErrUserNotFound,
		},
		"deleted": {
			userID:     7,
			balanceErr: model.ErrUserNotFound,
			wantErr:    model.ErrUserNotFound,
		},
		"balance failure": {
			userID:     7,
			balanceErr: failure,
			wantErr:    failure,
		},
		"missing mandatory balance": {
			userID:     7,
			balanceErr: model.ErrBalanceNotFound,
			wantErr:    model.ErrBalanceNotFound,
		},
	} {
		t.Run(name, func(t *testing.T) {
			storage := mock.NewMockDBStorage(gomock.NewController(t))
			ctx := context.Background()
			balance := model.Balance{Current: 123, Withdrawn: 456}
			if tc.userID > 0 {
				storage.EXPECT().GetBalance(ctx, tc.userID).Return(balance, tc.balanceErr)
			}

			got, err := service.NewBalance(storage).Get(ctx, tc.userID)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Zero(t, got)
				return
			}

			require.NoError(t, err)
			require.Equal(t, balance, got)
		})
	}
}
