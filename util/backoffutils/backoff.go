// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

// Package backoffutils implements common backoff features.
package backoffutils

import (
	"math"
	"math/rand"
	"time"
)

// JitterUp adds random jitter to the duration.
//
// This adds or subtracts time from the duration within a given jitter fraction.
// For example for 10s and jitter 0.1, it will return a time within [9s, 11s])
func JitterUp(duration time.Duration, jitter float64) time.Duration {
	multiplier := jitter * (rand.Float64()*2 - 1)
	jittered := float64(duration) * (1 + multiplier)
	// When duration is close to MaxInt64 the float64 product can reach or
	// exceed MaxInt64, and converting it back to time.Duration wraps to a
	// negative value. Clamp to the maximum duration instead, as the retry
	// package does.
	if jittered >= float64(math.MaxInt64) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(jittered)
}

// ExponentBase2 computes 2^(a-1) where a >= 1. If a is 0, the result is 0.
func ExponentBase2(a uint) uint {
	return (1 << a) >> 1
}
