// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.
package retry

import (
	"context"
	"testing"
	"time"
)

func TestBackoffExponential(t *testing.T) {
	scalar := 100 * time.Millisecond
	backoffFunc := BackoffExponential(scalar)
	var prev time.Duration
	// use 64 so we are past number of attempts where the duration multiplication would overflow
	for i := 1; i < 64; i++ {
		waitFor := backoffFunc(context.Background(), uint(i))
		if waitFor < prev {
			t.Fatalf("BackoffExponential(%d) = %v; want >= %v (previous attempt)", i, waitFor, prev)
		}
		prev = waitFor
	}
}

func TestBackoffExponentialWithJitter(t *testing.T) {
	scalar := 100 * time.Millisecond
	jitterFrac := 0.10
	backoffFunc := BackoffExponentialWithJitter(scalar, jitterFrac)
	// use 64 so we are past number of attempts where exponentBase2 would overflow
	for i := 0; i < 64; i++ {
		waitFor := backoffFunc(nil, uint(i))
		if waitFor < 0 {
			t.Errorf("BackoffExponentialWithJitter(%d) = %d; want >= 0", i, waitFor)
		}
	}
}

func TestBackoffExponentialWithJitterBounded(t *testing.T) {
	scalar := 100 * time.Millisecond
	jitterFrac := 0.10
	maxBound := 10 * time.Second
	backoff := BackoffExponentialWithJitterBounded(scalar, jitterFrac, maxBound)
	// use 64 so we are past number of attempts where exponentBase2 would overflow
	for i := 0; i < 64; i++ {
		waitFor := backoff(context.Background(), uint(i))
		if waitFor > maxBound {
			t.Fatalf("expected dur to be less than %v, got %v for %d", maxBound, waitFor, i)
		}
		if waitFor < 0 {
			t.Fatalf("expected dur to be greater than 0, got %v for %d", waitFor, i)
		}
	}
}

func TestBackoffExponentialWithJitterZeroScalar(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backoff BackoffFunc
	}{
		{name: "BackoffExponentialWithJitter", backoff: BackoffExponentialWithJitter(0, 0.10)},
		{name: "BackoffExponentialWithJitterBounded", backoff: BackoffExponentialWithJitterBounded(0, 0.10, 10*time.Second)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := 0; i < 64; i++ {
				if waitFor := tc.backoff(context.Background(), uint(i)); waitFor != 0 {
					t.Fatalf("expected zero backoff for zero scalar, got %v for attempt %d", waitFor, i)
				}
			}
		})
	}
}
