// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.
package retry

import (
	"context"
	"math"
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

func TestBackoffExponentialWithJitterLargeScalar(t *testing.T) {
	// With a 1s scalar, attempt 34 already computes a base wait of ~8.6e18ns,
	// within one jitter step of MaxInt64. Before the jitterUp clamp, the
	// float64 product could exceed MaxInt64 and come back as a negative
	// duration, so the interceptor would stop waiting between retries.
	// Each attempt is sampled repeatedly because the jitter is random.
	scalar := time.Second
	jitterFrac := 0.10
	backoffFunc := BackoffExponentialWithJitter(scalar, jitterFrac)
	for i := 0; i < 64; i++ {
		for sample := 0; sample < 50; sample++ {
			waitFor := backoffFunc(context.Background(), uint(i))
			if waitFor < 0 {
				t.Fatalf("BackoffExponentialWithJitter(%d) = %v; want >= 0", i, waitFor)
			}
			if waitFor > time.Duration(math.MaxInt64) {
				t.Fatalf("BackoffExponentialWithJitter(%d) = %v; want <= MaxInt64", i, waitFor)
			}
		}
	}
}

func TestJitterUpDoesNotOverflow(t *testing.T) {
	// jitterUp converts through float64, so a duration already at MaxInt64
	// overflows back to a negative duration whenever the random jitter
	// rolls positive. Sampled in a loop because the jitter is random.
	for i := 0; i < 1000; i++ {
		got := jitterUp(time.Duration(math.MaxInt64), 0.5)
		if got < 0 {
			t.Fatalf("jitterUp(MaxInt64, 0.5) = %v; want >= 0", got)
		}
		if got > time.Duration(math.MaxInt64) {
			t.Fatalf("jitterUp(MaxInt64, 0.5) = %v; want <= MaxInt64", got)
		}
	}
}
