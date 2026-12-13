// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

package logging

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestFieldsInjectExtractFromContext(t *testing.T) {
	c := context.Background()
	f := ExtractFields(c)
	require.Equal(t, Fields(nil), f)

	f = f.AppendUnique([]any{"a", "1", "b", "2"})
	require.Equal(t, Fields{"a", "1", "b", "2"}, f)

	c2 := InjectFields(c, f)

	// First context should be untouched.
	f = ExtractFields(c)
	require.Equal(t, Fields(nil), f)
	f = ExtractFields(c2)
	require.Equal(t, Fields{"a", "1", "b", "2"}, f)

	f = Fields{"a", "changed"}.WithUnique(f)
	require.Equal(t, Fields{"a", "changed", "b", "2"}, f)

	c3 := InjectFields(c, f)

	// Old contexts should be untouched.
	f = ExtractFields(c)
	require.Equal(t, Fields(nil), f)
	f = ExtractFields(c2)
	require.Equal(t, Fields{"a", "1", "b", "2"}, f)
	f = ExtractFields(c3)
	require.Equal(t, Fields{"a", "changed", "b", "2"}, f)
}

func TestFieldsDelete(t *testing.T) {
	f := Fields{"a", "1", "b", "2"}
	f.Delete("a")
	require.Equal(t, Fields{"b", "2"}, f)
	f.Delete("b")
	require.Equal(t, Fields{}, f)
	f.Delete("c")
	require.Equal(t, Fields{}, f)
}

func TestAddFields(t *testing.T) {
	c := InjectFields(context.Background(), Fields{"a", "2", "c", "3"})
	f := ExtractFields(c)
	require.Equal(t, Fields{"a", "2", "c", "3"}, f)
	AddFields(c, Fields{"a", "1", "b", "2"})

	// First context should have updated values.
	f = ExtractFields(c)
	require.Equal(t, Fields{"a", "1", "b", "2", "c", "3"}, f)
}

func TestDurationToTimeMillisFields(t *testing.T) {
	for _, tc := range []struct {
		duration time.Duration
		want     string
	}{
		{duration: 0, want: "0"},
		{duration: 1500 * time.Nanosecond, want: "0.001"},
		{duration: 1234 * time.Microsecond, want: "1.234"},
		{duration: 1500 * time.Millisecond, want: "1500"},
		{duration: 20 * time.Minute, want: "1200000"},
		{duration: 3*time.Hour + 123456*time.Microsecond, want: "10800123.456"},
	} {
		t.Run(tc.duration.String(), func(t *testing.T) {
			require.Equal(t, Fields{"grpc.time_ms", tc.want}, DurationToTimeMillisFields(tc.duration))
		})
	}
}

func TestDefaultErrorToCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want codes.Code
	}{
		{name: "nil", err: nil, want: codes.OK},
		{name: "status", err: status.Error(codes.NotFound, "not found"), want: codes.NotFound},
		{name: "wrapped status", err: fmt.Errorf("wrapped: %w", status.Error(codes.Aborted, "aborted")), want: codes.Aborted},
		{name: "plain error", err: errors.New("boom"), want: codes.Unknown},
		{name: "context canceled", err: context.Canceled, want: codes.Canceled},
		{name: "context deadline exceeded", err: context.DeadlineExceeded, want: codes.DeadlineExceeded},
		{name: "wrapped context canceled", err: fmt.Errorf("wrapped: %w", context.Canceled), want: codes.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, DefaultErrorToCode(tc.err))
		})
	}
}
