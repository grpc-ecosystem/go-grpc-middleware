// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

package ratelimit

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Limiter defines the interface to perform request rate limiting.
// If Limit function returns an error, the request will be rejected with the gRPC codes.ResourceExhausted and the provided error.
// Otherwise, the request will pass.
// If the error carries a gRPC status with details (for example google.rpc.RetryInfo), those details are kept on the
// returned status so that clients can act on them.
type Limiter interface {
	Limit(ctx context.Context) error
}

// UnaryServerInterceptor returns a new unary server interceptors that performs request rate limiting.
func UnaryServerInterceptor(limiter Limiter) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := limiter.Limit(ctx); err != nil {
			return nil, rejectedError(info.FullMethod, err)
		}
		return handler(ctx, req)
	}
}

// StreamServerInterceptor returns a new stream server interceptor that performs rate limiting on the request.
func StreamServerInterceptor(limiter Limiter) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if err := limiter.Limit(stream.Context()); err != nil {
			return rejectedError(info.FullMethod, err)
		}
		return handler(srv, stream)
	}
}

// UnaryClientInterceptor returns a new unary client interceptor that performs rate limiting on the request on the
// client side.
// This can be helpful for clients that want to limit the number of requests they send in a given time, potentially
// saving cost.
func UnaryClientInterceptor(limiter Limiter) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply interface{}, cc *grpc.ClientConn,
		invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
	) error {
		if err := limiter.Limit(ctx); err != nil {
			return rejectedError(method, err)
		}
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

// StreamClientInterceptor returns a new stream client interceptor that performs rate limiting on the request on the
// client side.
// This can be helpful for clients that want to limit the number of requests they send in a given time, potentially
// saving cost.
func StreamClientInterceptor(limiter Limiter) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		if err := limiter.Limit(ctx); err != nil {
			return nil, rejectedError(method, err)
		}
		return streamer(ctx, desc, cc, method, opts...)
	}
}

// rejectedError builds the ResourceExhausted error returned when the limiter rejects a request.
// If err carries a gRPC status with details, the details are copied onto the returned status.
func rejectedError(method string, err error) error {
	st := status.New(codes.ResourceExhausted,
		fmt.Sprintf("%s is rejected by grpc_ratelimit middleware, please retry later. %s", method, err))
	if limiterSt, ok := status.FromError(err); ok && len(limiterSt.Proto().GetDetails()) > 0 {
		// Copy the encoded details as they are, rather than decoding them for WithDetails, so that detail types
		// unknown to this binary are kept too.
		p := st.Proto()
		p.Details = limiterSt.Proto().GetDetails()
		return status.FromProto(p).Err()
	}
	return st.Err()
}
