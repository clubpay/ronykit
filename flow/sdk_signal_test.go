package flow

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/mocks"
)

func TestSDKSignalFallsBackToDeprecatingBackend(t *testing.T) {
	ctx := context.Background()
	notFound := serviceerror.NewNotFound("workflow not found")
	otherErr := errors.New("unavailable")

	tests := []struct {
		name      string
		newErr    error
		withOld   bool
		oldCalled bool
		wantErr   error
	}{
		{name: "found on default backend", newErr: nil, withOld: true},
		{name: "not found falls back", newErr: notFound, withOld: true, oldCalled: true},
		{name: "other error does not fall back", newErr: otherErr, withOld: true, wantErr: otherErr},
		{name: "no deprecating backend", newErr: notFound, wantErr: notFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newCli := mocks.NewClient(t)
			newCli.On("SignalWorkflow", mock.Anything, "wf-1", "", "sig", "arg").Return(tt.newErr).Once()

			cfg := SDKConfig{DefaultBackend: &mockBackend{cli: newCli}}

			if tt.withOld {
				oldCli := mocks.NewClient(t)
				if tt.oldCalled {
					oldCli.On("SignalWorkflow", mock.Anything, "wf-1", "", "sig", "arg").Return(nil).Once()
				}

				cfg.DeprecatingBackend = &mockBackend{cli: oldCli}
			}

			err := NewSDK(cfg).Signal(ctx, "wf-1", "sig", "arg")
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)

				return
			}

			require.NoError(t, err)
		})
	}
}
