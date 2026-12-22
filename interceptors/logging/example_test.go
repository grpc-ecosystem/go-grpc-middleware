// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

package logging_test

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/logging"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ExampleLoggerFunc_errorsOnly shows how to log only unsuccessful RPCs.
func ExampleLoggerFunc_errorsOnly() {
	// An existing logger adapter.
	logger := logging.LoggerFunc(func(_ context.Context, level logging.Level, msg string, _ ...any) {
		fmt.Println(slog.Level(level), msg)
	})

	// Filter on the final gRPC status without changing the log level.
	errorsOnly := logging.LoggerFunc(func(ctx context.Context, level logging.Level, msg string, fields ...any) {
		it := logging.Fields(fields).Iterator()
		for it.Next() {
			key, value := it.At()
			if key == "grpc.code" && value == codes.OK.String() {
				return
			}
		}
		logger.Log(ctx, level, msg, fields...)
	})

	interceptor := logging.UnaryServerInterceptor(errorsOnly, logging.WithLogOnEvents(logging.FinishCall))

	// Simulate a successful call and two calls with different errors.
	for _, code := range []codes.Code{codes.OK, codes.InvalidArgument, codes.Internal} {
		_, _ = interceptor(context.Background(), nil, &grpc.UnaryServerInfo{
			FullMethod: "/example.Service/Get",
		}, func(context.Context, any) (any, error) {
			return nil, status.Error(code, "example error")
		})
	}

	// Output:
	// INFO finished call
	// ERROR finished call
}
