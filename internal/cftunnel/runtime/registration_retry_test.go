package runtime

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudflare/cloudflared/tunnelrpc/proto"
	capnp "zombiezen.com/go/capnproto2"
)

func TestRegistrationRetryPolicySurvivesQUICWrapping(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		cause        string
		retryable    bool
		wantAttempts int
	}{
		{"invalid tunnel secret", false, 1},
		{"edge temporarily unavailable", true, 3},
		{"EDUPCONN", false, 3},
	} {
		_, seg, err := capnp.NewMessage(capnp.SingleSegment(nil))
		if err != nil {
			t.Fatal(err)
		}
		response, err := proto.NewConnectionResponse(seg)
		if err != nil {
			t.Fatal(err)
		}
		wireError, err := response.Result().NewError()
		if err != nil {
			t.Fatal(err)
		}
		if err := wireError.SetCause(test.cause); err != nil {
			t.Fatal(err)
		}
		wireError.SetShouldRetry(test.retryable)
		wireError.SetRetryAfter(int64(time.Millisecond))
		_, registrationErr := decodeRuntimeConnectionResponse(response)
		var classified *runtimeRegistrationError
		if !errors.As(registrationErr, &classified) || classified.retryAfter != time.Millisecond {
			t.Fatalf("lost registration policy: %v", registrationErr)
		}
		runner := NewBridgeRunner(testSession(t, "quic"), newDiscardSlogLogger())
		runner.maxConnRetries = 2
		runner.backoffBase = 0
		attempts := 0
		runner.instanceFactory = func(Session, *slog.Logger, InstanceOptions) (bridgeInstance, error) {
			return bridgeInstanceFunc(func(context.Context) error {
				attempts++
				return &ControlStreamError{Cause: registrationErr}
			}), nil
		}
		err = runner.runConnectionWithRetry(context.Background(), 0, nil)
		if attempts != test.wantAttempts || !errors.Is(err, registrationErr) {
			t.Fatalf("cause=%q retryable=%v: attempts=%d, error=%v", test.cause, test.retryable, attempts, err)
		}
	}
}

func TestWrappedRPCFailureIsRetried(t *testing.T) {
	t.Parallel()
	runner := NewBridgeRunner(testSession(t, "quic"), newDiscardSlogLogger())
	runner.backoffBase = 0
	cause := errors.New("RPC connection reset")
	attempts := 0
	runner.instanceFactory = func(Session, *slog.Logger, InstanceOptions) (bridgeInstance, error) {
		return bridgeInstanceFunc(func(context.Context) error {
			attempts++
			if attempts == 1 {
				return &ControlStreamError{Cause: wrapRuntimeRPCError(cause)}
			}
			return nil
		}), nil
	}
	if err := runner.runConnectionWithRetry(context.Background(), 0, nil); err != nil || attempts != 2 {
		t.Fatalf("RPC failure not retried: attempts=%d, error=%v", attempts, err)
	}
}

func TestRegistrationBackoffRespectsServerAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runner := NewBridgeRunner(testSession(t, "quic"), newDiscardSlogLogger())
		start := time.Now()
		if err := runner.waitBackoff(context.Background(), 1, time.Minute); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != time.Minute {
			t.Fatalf("server retry delay not respected: %s", elapsed)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		start = time.Now()
		if err := runner.waitBackoff(ctx, 1, time.Hour); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("server backoff did not honor cancellation: %v", err)
		}
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Fatalf("cancellation took %s", elapsed)
		}
	})
}
