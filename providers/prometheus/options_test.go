// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

package prometheus

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestWithHistogramOpts(t *testing.T) {
	in := &prometheus.HistogramOpts{
		Buckets:                         []float64{0.1, 1, 10},
		NativeHistogramBucketFactor:     1.1,
		NativeHistogramZeroThreshold:    0.001,
		NativeHistogramMaxBucketNumber:  100,
		NativeHistogramMinResetDuration: time.Hour,
		NativeHistogramMaxZeroThreshold: 0.01,
		NativeHistogramMaxExemplars:     -1,
		NativeHistogramExemplarTTL:      time.Minute,
	}

	got := histogramOptions{WithHistogramOpts(in)}.apply(&prometheus.HistogramOpts{
		Name: "grpc_server_handling_seconds",
		Help: "help",
	})

	require.Equal(t, prometheus.HistogramOpts{
		Name:                            "grpc_server_handling_seconds",
		Help:                            "help",
		Buckets:                         []float64{0.1, 1, 10},
		NativeHistogramBucketFactor:     1.1,
		NativeHistogramZeroThreshold:    0.001,
		NativeHistogramMaxBucketNumber:  100,
		NativeHistogramMinResetDuration: time.Hour,
		NativeHistogramMaxZeroThreshold: 0.01,
		NativeHistogramMaxExemplars:     -1,
		NativeHistogramExemplarTTL:      time.Minute,
	}, got)
}
