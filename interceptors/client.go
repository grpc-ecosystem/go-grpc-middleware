// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

// Go gRPC Middleware monitoring interceptors for client-side gRPC.

package interceptors

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// UnaryClientInterceptor is a gRPC client-side interceptor that provides reporting for Unary RPCs.
func UnaryClientInterceptor(reportable ClientReportable) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		r := newReport(NewClientCallMeta(method, nil, req))
		reporter, newCtx := reportable.ClientReporter(ctx, r.callMeta)

		reporter.PostMsgSend(req, nil, time.Since(r.startTime))
		err := invoker(newCtx, method, req, reply, cc, opts...)
		reporter.PostMsgReceive(reply, err, time.Since(r.startTime))
		reporter.PostCall(err, time.Since(r.startTime))
		return err
	}
}

// StreamClientInterceptor is a gRPC client-side interceptor that provides reporting for Stream RPCs.
func StreamClientInterceptor(reportable ClientReportable) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		r := newReport(NewClientCallMeta(method, desc, nil))
		reporter, newCtx := reportable.ClientReporter(ctx, r.callMeta)

		clientStream, err := streamer(newCtx, desc, cc, method, opts...)
		if err != nil {
			reporter.PostCall(err, time.Since(r.startTime))
			return nil, err
		}
		s := &monitoredClientStream{ClientStream: clientStream, startTime: r.startTime, hasServerStream: desc.ServerStreams, reporter: reporter}
		s.stopCancelWatch = context.AfterFunc(newCtx, func() { s.reportCanceled(newCtx.Err()) })
		return s, nil
	}
}

// monitoredClientStream wraps grpc.ClientStream allowing each Sent/Recv of message to report.
type monitoredClientStream struct {
	grpc.ClientStream

	startTime       time.Time
	hasServerStream bool
	reporter        Reporter
	finishOnce      sync.Once

	stopCancelWatch func() bool
	recvMu          sync.Mutex // held during RecvMsg
}

// reportCanceled reports the completion of a stream that the caller ended by canceling its context. After that the
// caller doesn't have to receive again.
func (s *monitoredClientStream) reportCanceled(ctxErr error) {
	// After the deadline the caller can still receive the messages and the status that have already arrived.
	if !errors.Is(ctxErr, context.Canceled) {
		return
	}
	// The status from a pending RecvMsg takes precedence.
	s.recvMu.Lock()
	defer s.recvMu.Unlock()
	s.reportOnce(status.FromContextError(ctxErr).Err())
}

func (s *monitoredClientStream) SendMsg(m any) error {
	start := time.Now()
	err := s.ClientStream.SendMsg(m)
	s.reporter.PostMsgSend(m, err, time.Since(start))
	// On io.EOF the status comes from RecvMsg. Any other error ends the stream.
	if err != nil && !errors.Is(err, io.EOF) {
		s.finish(err)
	}
	return err
}

func (s *monitoredClientStream) finish(err error) {
	s.stopCancelWatch()
	s.reportOnce(err)
}

// Canceling the context, SendMsg, CloseSend and RecvMsg can run concurrently, and repeated receives can
// return the same terminal error. Only report the first completion.
func (s *monitoredClientStream) reportOnce(err error) {
	s.finishOnce.Do(func() {
		s.reporter.PostCall(err, time.Since(s.startTime))
	})
}

func (s *monitoredClientStream) CloseSend() error {
	err := s.ClientStream.CloseSend()
	if err != nil {
		s.finish(err)
	}
	return err
}

func (s *monitoredClientStream) RecvMsg(m any) error {
	s.recvMu.Lock()
	defer s.recvMu.Unlock()

	start := time.Now()
	err := s.ClientStream.RecvMsg(m)
	s.reporter.PostMsgReceive(m, err, time.Since(start))

	if s.hasServerStream && errors.Is(err, io.EOF) {
		s.finish(nil)
	} else if err != nil || !s.hasServerStream {
		s.finish(err)
	}
	return err
}
