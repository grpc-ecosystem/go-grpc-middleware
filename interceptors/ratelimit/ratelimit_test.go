// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

const errMsgFake = "fake error"

type ctxKey string

var ctxKeyShouldLimit = ctxKey("shouldLimit")

type mockGRPCServerStream struct {
	grpc.ServerStream

	ctx context.Context
}

func (m *mockGRPCServerStream) Context() context.Context {
	return m.ctx
}

type mockContextBasedLimiter struct{}

func (*mockContextBasedLimiter) Limit(ctx context.Context) error {
	shouldLimit, _ := ctx.Value(ctxKeyShouldLimit).(bool)

	if shouldLimit {
		return errors.New("rate limit exceeded")
	}

	return nil
}

func TestUnaryServerInterceptor_RateLimitPass(t *testing.T) {
	limiter := new(mockContextBasedLimiter)
	ctx := context.WithValue(context.Background(), ctxKeyShouldLimit, false)

	interceptor := UnaryServerInterceptor(limiter)
	handler := func(ctx context.Context, req any) (any, error) {
		return nil, errors.New(errMsgFake)
	}
	info := &grpc.UnaryServerInfo{
		FullMethod: "FakeMethod",
	}
	resp, err := interceptor(ctx, nil, info, handler)
	assert.Nil(t, resp)
	assert.EqualError(t, err, errMsgFake)
}

func TestStreamServerInterceptor_RateLimitPass(t *testing.T) {
	limiter := new(mockContextBasedLimiter)
	ctx := context.WithValue(context.Background(), ctxKeyShouldLimit, false)

	interceptor := StreamServerInterceptor(limiter)
	handler := func(srv any, stream grpc.ServerStream) error {
		return errors.New(errMsgFake)
	}
	info := &grpc.StreamServerInfo{
		FullMethod: "FakeMethod",
	}
	err := interceptor(nil, &mockGRPCServerStream{ctx: ctx}, info, handler)
	assert.EqualError(t, err, errMsgFake)
}

func TestUnaryServerInterceptor_RateLimitFail(t *testing.T) {
	limiter := new(mockContextBasedLimiter)
	ctx := context.WithValue(context.Background(), ctxKeyShouldLimit, true)

	interceptor := UnaryServerInterceptor(limiter)
	called := false
	handler := func(ctx context.Context, req any) (any, error) {
		called = true
		return nil, errors.New(errMsgFake)
	}
	info := &grpc.UnaryServerInfo{
		FullMethod: "FakeMethod",
	}
	resp, err := interceptor(ctx, nil, info, handler)
	expErr := status.Errorf(
		codes.ResourceExhausted,
		"%s is rejected by grpc_ratelimit middleware, please retry later. %s",
		info.FullMethod,
		"rate limit exceeded",
	)
	assert.Nil(t, resp)
	require.EqualError(t, err, expErr.Error())
	assert.False(t, called)
}

func TestStreamServerInterceptor_RateLimitFail(t *testing.T) {
	limiter := new(mockContextBasedLimiter)
	ctx := context.WithValue(context.Background(), ctxKeyShouldLimit, true)

	interceptor := StreamServerInterceptor(limiter)
	called := false
	handler := func(srv any, stream grpc.ServerStream) error {
		called = true
		return errors.New(errMsgFake)
	}
	info := &grpc.StreamServerInfo{
		FullMethod: "FakeMethod",
	}
	err := interceptor(nil, &mockGRPCServerStream{ctx: ctx}, info, handler)
	expErr := status.Errorf(
		codes.ResourceExhausted,
		"%s is rejected by grpc_ratelimit middleware, please retry later. %s",
		info.FullMethod,
		"rate limit exceeded",
	)

	require.EqualError(t, err, expErr.Error())
	assert.False(t, called)
}

func TestUnaryClientInterceptor_RateLimitPass(t *testing.T) {
	limiter := new(mockContextBasedLimiter)
	ctx := context.WithValue(context.Background(), ctxKeyShouldLimit, false)

	interceptor := UnaryClientInterceptor(limiter)
	invoker := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
		return errors.New(errMsgFake)
	}
	err := interceptor(ctx, "FakeMethod", nil, nil, nil, invoker)
	assert.EqualError(t, err, errMsgFake)
}

func TestStreamClientInterceptor_RateLimitPass(t *testing.T) {
	limiter := new(mockContextBasedLimiter)
	ctx := context.WithValue(context.Background(), ctxKeyShouldLimit, false)

	interceptor := StreamClientInterceptor(limiter)
	invoker := func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		return nil, errors.New(errMsgFake)
	}
	_, err := interceptor(ctx, nil, nil, "FakeMethod", invoker)
	assert.EqualError(t, err, errMsgFake)
}

func TestUnaryClientInterceptor_RateLimitFail(t *testing.T) {
	limiter := new(mockContextBasedLimiter)
	ctx := context.WithValue(context.Background(), ctxKeyShouldLimit, true)

	interceptor := UnaryClientInterceptor(limiter)
	called := false
	invoker := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
		called = true
		return errors.New(errMsgFake)
	}
	err := interceptor(ctx, "FakeMethod", nil, nil, nil, invoker)
	expErr := status.Errorf(
		codes.ResourceExhausted,
		"%s is rejected by grpc_ratelimit middleware, please retry later. %s",
		"FakeMethod",
		"rate limit exceeded",
	)
	require.EqualError(t, err, expErr.Error())
	assert.False(t, called)
}

func TestStreamClientInterceptor_RateLimitFail(t *testing.T) {
	limiter := new(mockContextBasedLimiter)
	ctx := context.WithValue(context.Background(), ctxKeyShouldLimit, true)

	interceptor := StreamClientInterceptor(limiter)
	called := false
	invoker := func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		called = true
		return nil, errors.New(errMsgFake)
	}
	_, err := interceptor(ctx, nil, nil, "FakeMethod", invoker)
	expErr := status.Errorf(
		codes.ResourceExhausted,
		"%s is rejected by grpc_ratelimit middleware, please retry later. %s",
		"FakeMethod",
		"rate limit exceeded",
	)
	require.EqualError(t, err, expErr.Error())
	assert.False(t, called)
}

type errLimiter struct{ err error }

func (l errLimiter) Limit(context.Context) error { return l.err }

func retryInfoErr(t *testing.T) error {
	t.Helper()
	st, err := status.New(codes.Unavailable, "slow down").WithDetails(
		&errdetails.RetryInfo{RetryDelay: durationpb.New(1500 * time.Millisecond)},
	)
	require.NoError(t, err)
	return st.Err()
}

type rejection struct {
	interceptor string
	err         error
}

// rejectWith runs each interceptor with a limiter that returns limitErr and returns the errors they produce.
func rejectWith(t *testing.T, limitErr error) []rejection {
	t.Helper()
	limiter := errLimiter{err: limitErr}
	const method = "FakeMethod"

	_, unaryServerErr := UnaryServerInterceptor(limiter)(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: method},
		func(ctx context.Context, req any) (any, error) {
			t.Fatal("handler must not be called")
			return nil, nil
		})
	streamServerErr := StreamServerInterceptor(limiter)(nil, &mockGRPCServerStream{ctx: context.Background()}, &grpc.StreamServerInfo{FullMethod: method},
		func(srv any, stream grpc.ServerStream) error {
			t.Fatal("handler must not be called")
			return nil
		})
	unaryClientErr := UnaryClientInterceptor(limiter)(context.Background(), method, nil, nil, nil,
		func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
			t.Fatal("invoker must not be called")
			return nil
		})
	_, streamClientErr := StreamClientInterceptor(limiter)(context.Background(), nil, nil, method,
		func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			t.Fatal("streamer must not be called")
			return nil, nil
		})

	return []rejection{
		{interceptor: "UnaryServer", err: unaryServerErr},
		{interceptor: "StreamServer", err: streamServerErr},
		{interceptor: "UnaryClient", err: unaryClientErr},
		{interceptor: "StreamClient", err: streamClientErr},
	}
}

func TestInterceptors_RateLimitFail_KeepsStatusDetails(t *testing.T) {
	tests := []struct {
		name     string
		limitErr error
	}{
		{
			name:     "status error",
			limitErr: retryInfoErr(t),
		},
		{
			name:     "wrapped status error",
			limitErr: fmt.Errorf("limiter: %w", retryInfoErr(t)),
		},
	}
	for _, tt := range tests {
		for _, r := range rejectWith(t, tt.limitErr) {
			t.Run(tt.name+"/"+r.interceptor, func(t *testing.T) {
				st, ok := status.FromError(r.err)
				require.True(t, ok)
				assert.Equal(t, codes.ResourceExhausted, st.Code())
				assert.Equal(t, fmt.Sprintf("FakeMethod is rejected by grpc_ratelimit middleware, please retry later. %s", tt.limitErr), st.Message())

				require.Len(t, st.Details(), 1)
				retryInfo, ok := st.Details()[0].(*errdetails.RetryInfo)
				require.True(t, ok, "detail is %T", st.Details()[0])
				assert.Equal(t, 1500*time.Millisecond, retryInfo.GetRetryDelay().AsDuration())
			})
		}
	}
}

func TestInterceptors_RateLimitFail_NoDetails(t *testing.T) {
	tests := []struct {
		name     string
		limitErr error
	}{
		{
			name:     "plain error",
			limitErr: errors.New("rate limit exceeded"),
		},
		{
			name:     "status error without details",
			limitErr: status.Error(codes.Unavailable, "slow down"),
		},
	}
	for _, tt := range tests {
		for _, r := range rejectWith(t, tt.limitErr) {
			t.Run(tt.name+"/"+r.interceptor, func(t *testing.T) {
				st, ok := status.FromError(r.err)
				require.True(t, ok)
				assert.Equal(t, codes.ResourceExhausted, st.Code())
				assert.Empty(t, st.Details())
			})
		}
	}
}
