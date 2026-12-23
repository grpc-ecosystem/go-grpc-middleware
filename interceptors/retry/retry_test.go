// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

package retry

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grpc-ecosystem/go-grpc-middleware/v2/testing/testpb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

var (
	retriableErrors = []codes.Code{codes.Unavailable, codes.DataLoss}
	noSleep         = 0 * time.Second
	retryTimeout    = 50 * time.Millisecond
)

// waitRecorder replaces the real backoff wait: it records the requested
// durations instead of sleeping, so tests don't depend on wall time.
type waitRecorder struct {
	waits []time.Duration
}

func (w *waitRecorder) waitFunc(_ context.Context, waitTime time.Duration) error {
	w.waits = append(w.waits, waitTime)
	return nil
}

func withWaitFunc(f func(ctx context.Context, waitTime time.Duration) error) CallOption {
	return CallOption{applyFunc: func(o *options) {
		o.waitFunc = f
	}}
}

type failingService struct {
	testpb.TestServiceServer
	mu sync.Mutex

	reqCounter uint
	reqModulo  uint
	reqSleep   time.Duration
	reqError   codes.Code
}

func (s *failingService) resetFailingConfiguration(modulo uint, errorCode codes.Code, sleepTime time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.reqCounter = 0
	s.reqModulo = modulo
	s.reqError = errorCode
	s.reqSleep = sleepTime
}

func (s *failingService) requestCount() uint {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reqCounter
}

func (s *failingService) maybeFailRequest() error {
	s.mu.Lock()
	s.reqCounter += 1
	reqModulo := s.reqModulo
	reqCounter := s.reqCounter
	reqSleep := s.reqSleep
	reqError := s.reqError
	s.mu.Unlock()
	if (reqModulo > 0) && (reqCounter%reqModulo == 0) {
		return nil
	}
	time.Sleep(reqSleep)
	return status.Error(reqError, "maybeFailRequest: failing it")
}

func (s *failingService) Ping(ctx context.Context, ping *testpb.PingRequest) (*testpb.PingResponse, error) {
	if err := s.maybeFailRequest(); err != nil {
		return nil, err
	}
	return s.TestServiceServer.Ping(ctx, ping)
}

func (s *failingService) PingList(ping *testpb.PingListRequest, stream testpb.TestService_PingListServer) error {
	if err := s.maybeFailRequest(); err != nil {
		return err
	}
	return s.TestServiceServer.PingList(ping, stream)
}

func (s *failingService) PingStream(stream testpb.TestService_PingStreamServer) error {
	if err := s.maybeFailRequest(); err != nil {
		return err
	}
	return s.TestServiceServer.PingStream(stream)
}

func TestRetrySuite(t *testing.T) {
	service := &failingService{
		TestServiceServer: &testpb.TestPingService{},
	}
	waiter := &waitRecorder{}
	unaryInterceptor := UnaryClientInterceptor(
		WithCodes(retriableErrors...),
		WithMax(3),
		WithBackoff(BackoffLinear(retryTimeout)),
		withWaitFunc(waiter.waitFunc),
	)
	streamInterceptor := StreamClientInterceptor(
		WithCodes(retriableErrors...),
		WithMax(3),
		WithBackoff(BackoffLinear(retryTimeout)),
		withWaitFunc(waiter.waitFunc),
	)
	s := &RetrySuite{
		srv: service,
		InterceptorTestSuite: &testpb.InterceptorTestSuite{
			TestService: service,
			ClientOpts: []grpc.DialOption{
				grpc.WithStreamInterceptor(streamInterceptor),
				grpc.WithUnaryInterceptor(unaryInterceptor),
			},
		},
	}
	suite.Run(t, s)
}

type RetrySuite struct {
	*testpb.InterceptorTestSuite
	srv *failingService
}

func (s *RetrySuite) SetupTest() {
	s.srv.resetFailingConfiguration( /* don't fail */ 0, codes.OK, noSleep)
}

func (s *RetrySuite) TestUnary_FailsOnNonRetriableError() {
	s.srv.resetFailingConfiguration(5, codes.Internal, noSleep)
	_, err := s.Client.Ping(s.SimpleCtx(), testpb.GoodPing)
	s.Require().Error(err, "error must occur from the failing service")
	s.Require().Equal(codes.Internal, status.Code(err), "failure code must come from retrier")
	s.Require().EqualValues(1, s.srv.requestCount(), "one request should have been made")
}

func (s *RetrySuite) TestUnary_FailsOnNonRetriableContextError() {
	s.srv.resetFailingConfiguration(5, codes.Canceled, noSleep)
	_, err := s.Client.Ping(s.SimpleCtx(), testpb.GoodPing)
	s.Require().Error(err, "error must occur from the failing service")
	s.Require().Equal(codes.Canceled, status.Code(err), "failure code must come from retrier")
	s.Require().EqualValues(1, s.srv.requestCount(), "one request should have been made")
}

func (s *RetrySuite) TestCallOptionsDontPanicWithoutInterceptor() {
	// Fix for https://github.com/grpc-ecosystem/go-grpc-middleware/issues/37
	// If this code doesn't panic, that's good.
	s.srv.resetFailingConfiguration(100, codes.DataLoss, noSleep) // doesn't matter all requests should fail
	nonMiddlewareClient := s.NewClient()
	_, err := nonMiddlewareClient.Ping(s.SimpleCtx(), testpb.GoodPing,
		WithMax(5),
		WithBackoff(BackoffLinear(1*time.Millisecond)),
		WithCodes(codes.DataLoss),
		WithPerRetryTimeout(1*time.Millisecond),
	)
	s.Require().Error(err)
}

func (s *RetrySuite) TestServerStream_FailsOnNonRetriableError() {
	s.srv.resetFailingConfiguration(5, codes.Internal, noSleep)
	stream, err := s.Client.PingList(s.SimpleCtx(), testpb.GoodPingList)
	s.Require().NoError(err, "should not fail on establishing the stream")
	_, err = stream.Recv()
	s.Require().Error(err, "error must occur from the failing service")
	s.Require().Equal(codes.Internal, status.Code(err), "failure code must come from retrier")
}

func (s *RetrySuite) TestUnary_SucceedsOnRetriableError() {
	s.srv.resetFailingConfiguration(3, codes.DataLoss, noSleep) // see retriable_errors
	out, err := s.Client.Ping(s.SimpleCtx(), testpb.GoodPing)
	s.Require().NoError(err, "the third invocation should succeed")
	s.Require().NotNil(out, "Pong must be not nil")
	s.Require().EqualValues(3, s.srv.requestCount(), "three requests should have been made")
}

func (s *RetrySuite) TestUnary_OverrideFromDialOpts() {
	s.srv.resetFailingConfiguration(5, codes.ResourceExhausted, noSleep) // default is 3 and retriable_errors
	out, err := s.Client.Ping(s.SimpleCtx(), testpb.GoodPing, WithCodes(codes.ResourceExhausted), WithMax(5))
	s.Require().NoError(err, "the fifth invocation should succeed")
	s.Require().NotNil(out, "Pong must be not nil")
	s.Require().EqualValues(5, s.srv.requestCount(), "five requests should have been made")
}

func (s *RetrySuite) TestUnary_OverrideFromDialOpts2() {
	s.srv.resetFailingConfiguration(5, codes.ResourceExhausted, noSleep) // default is 3 and retriable_errors
	out, err := s.Client.Ping(s.SimpleCtx(), testpb.GoodPing, WithRetriable(func(err error) bool {
		return strings.Contains(err.Error(), "maybeFailRequest")
	}), WithMax(5))
	s.Require().NoError(err, "the fifth invocation should succeed")
	s.Require().NotNil(out, "Pong must be not nil")
	s.Require().EqualValues(5, s.srv.requestCount(), "five requests should have been made")
}

func (s *RetrySuite) TestUnary_OnRetryCallbackCalled() {
	retryCallbackCount := 0

	s.srv.resetFailingConfiguration(3, codes.Unavailable, noSleep) // see retriable_errors
	out, err := s.Client.Ping(s.SimpleCtx(), testpb.GoodPing,
		WithOnRetryCallback(func(ctx context.Context, attempt uint, err error) {
			retryCallbackCount++
		}),
	)

	s.Require().NoError(err, "the third invocation should succeed")
	s.Require().NotNil(out, "Pong must be not nil")
	s.Require().Equal(2, retryCallbackCount, "two retry callbacks should be called")
}

func (s *RetrySuite) TestUnary_OnRetryCallbackNotCalledOnNonRetriableError() {
	retryCallbackCount := 0

	s.srv.resetFailingConfiguration(3, codes.Internal, noSleep) // see retriable_errors
	out, err := s.Client.Ping(s.SimpleCtx(), testpb.GoodPing,
		WithOnRetryCallback(func(ctx context.Context, attempt uint, err error) {
			retryCallbackCount++
		}),
	)

	s.Require().Error(err, "should result in an error")
	s.Require().Nil(out, "out should be nil")
	s.Require().Equal(0, retryCallbackCount, "no retry callbacks should be called")
}

func (s *RetrySuite) TestServerStream_SucceedsOnRetriableError() {
	s.srv.resetFailingConfiguration(3, codes.DataLoss, noSleep) // see retriable_errors
	stream, err := s.Client.PingList(s.SimpleCtx(), testpb.GoodPingList)
	s.Require().NoError(err, "establishing the connection must always succeed")
	s.assertPingListWasCorrect(stream)
	s.Require().EqualValues(3, s.srv.requestCount(), "three requests should have been made")
}

func (s *RetrySuite) TestServerStream_OverrideFromContext() {
	s.srv.resetFailingConfiguration(5, codes.ResourceExhausted, noSleep) // default is 3 and retriable_errors
	stream, err := s.Client.PingList(s.SimpleCtx(), testpb.GoodPingList, WithCodes(codes.ResourceExhausted), WithMax(5))
	s.Require().NoError(err, "establishing the connection must always succeed")
	s.assertPingListWasCorrect(stream)
	s.Require().EqualValues(5, s.srv.requestCount(), "three requests should have been made")
}

func (s *RetrySuite) TestServerStream_OverrideFromContext2() {
	s.srv.resetFailingConfiguration(5, codes.ResourceExhausted, noSleep) // default is 3 and retriable_errors
	stream, err := s.Client.PingList(s.SimpleCtx(), testpb.GoodPingList, WithRetriable(func(err error) bool {
		return strings.Contains(err.Error(), "maybeFailRequest")
	}), WithMax(5))
	s.Require().NoError(err, "establishing the connection must always succeed")
	s.assertPingListWasCorrect(stream)
	s.Require().EqualValues(5, s.srv.requestCount(), "three requests should have been made")
}

func (s *RetrySuite) TestServerStream_OnRetryCallbackCalled() {
	retryCallbackCount := 0

	s.srv.resetFailingConfiguration(3, codes.Unavailable, noSleep) // see retriable_errors
	stream, err := s.Client.PingList(s.SimpleCtx(), testpb.GoodPingList,
		WithOnRetryCallback(func(ctx context.Context, attempt uint, err error) {
			retryCallbackCount++
		}),
	)

	s.Require().NoError(err, "establishing the connection must always succeed")
	s.assertPingListWasCorrect(stream)
	s.Require().Equal(2, retryCallbackCount, "two retry callbacks should be called")
}

func (s *RetrySuite) TestServerStream_CallFailsOnOutOfRetries() {
	restarted := s.RestartServer(3 * retryTimeout)
	_, err := s.Client.PingList(s.SimpleCtx(), testpb.GoodPingList)

	s.Require().Error(err, "establishing the connection should not succeed")
	s.Assert().Equal(codes.Unavailable, status.Code(err))

	<-restarted
}

func (s *RetrySuite) TestServerStream_CallFailsOnDeadlineExceeded() {
	restarted := s.RestartServer(3 * retryTimeout)
	ctx, cancel := context.WithTimeout(context.TODO(), retryTimeout)
	defer cancel()
	// A wait that never completes on its own, so the parent deadline is what
	// interrupts the backoff between attempts.
	_, err := s.Client.PingList(ctx, testpb.GoodPingList, withWaitFunc(func(ctx context.Context, _ time.Duration) error {
		<-ctx.Done()
		return contextErrToGrpcErr(ctx.Err())
	}))

	s.Require().Error(err, "establishing the connection should not succeed")
	s.Assert().Equal(codes.DeadlineExceeded, status.Code(err))

	<-restarted
}

func (s *RetrySuite) TestServerStream_CallRetrySucceeds() {
	restarted := s.RestartServer(retryTimeout)
	s.srv.resetFailingConfiguration(3, codes.Unavailable, noSleep)

	// WaitForReady parks the first attempt until the connection has
	// re-established after the restart; the failing service then exercises
	// the retry path until its third request succeeds.
	stream, err := s.Client.PingList(s.SimpleCtx(), testpb.GoodPingList,
		WithMax(40),
		grpc.WaitForReady(true),
	)
	s.Require().NoError(err, "establishing the connection should succeed")
	s.assertPingListWasCorrect(stream)
	s.Require().EqualValues(3, s.srv.requestCount(), "three requests should have been made")

	<-restarted
}

func (s *RetrySuite) assertPingListWasCorrect(stream testpb.TestService_PingListClient) {
	s.T().Helper()

	count := 0
	for {
		pong, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		s.Require().NoError(err, "no errors during receive on client side")
		s.Require().NotNil(pong, "received values must not be nil")
		s.Require().Equal(testpb.GoodPingList.Value, pong.Value, "the returned pong contained the outgoing ping")
		count += 1
	}
	s.Require().Equal(testpb.ListResponseCount, count, "should have received all ping items")
}

type trackedInterceptor struct {
	called int
}

func (ti *trackedInterceptor) UnaryClientInterceptor(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	ti.called++
	return invoker(ctx, method, req, reply, cc, opts...)
}

func (ti *trackedInterceptor) StreamClientInterceptor(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	ti.called++
	return streamer(ctx, desc, cc, method, opts...)
}

func TestChainedRetrySuite(t *testing.T) {
	service := &failingService{
		TestServiceServer: &testpb.TestPingService{},
	}
	preRetryInterceptor := &trackedInterceptor{}
	postRetryInterceptor := &trackedInterceptor{}
	s := &ChainedRetrySuite{
		srv:                  service,
		preRetryInterceptor:  preRetryInterceptor,
		postRetryInterceptor: postRetryInterceptor,
		InterceptorTestSuite: &testpb.InterceptorTestSuite{
			TestService: service,
			ClientOpts: []grpc.DialOption{
				grpc.WithChainUnaryInterceptor(
					preRetryInterceptor.UnaryClientInterceptor,
					UnaryClientInterceptor(),
					postRetryInterceptor.UnaryClientInterceptor,
				),
				grpc.WithChainStreamInterceptor(
					preRetryInterceptor.StreamClientInterceptor,
					StreamClientInterceptor(),
					postRetryInterceptor.StreamClientInterceptor,
				),
			},
		},
	}
	suite.Run(t, s)
}

type ChainedRetrySuite struct {
	*testpb.InterceptorTestSuite
	srv                  *failingService
	preRetryInterceptor  *trackedInterceptor
	postRetryInterceptor *trackedInterceptor
}

func (s *ChainedRetrySuite) SetupTest() {
	s.srv.resetFailingConfiguration( /* don't fail */ 0, codes.OK, noSleep)
	s.preRetryInterceptor.called = 0
	s.postRetryInterceptor.called = 0
}

func (s *ChainedRetrySuite) TestUnaryWithChainedInterceptors_NoFailure() {
	_, err := s.Client.Ping(s.SimpleCtx(), testpb.GoodPing, WithMax(2))
	s.Require().NoError(err, "the invocation should succeed")
	s.Require().EqualValues(1, s.srv.requestCount(), "one request should have been made")
	s.Require().Equal(1, s.preRetryInterceptor.called, "pre-retry interceptor should be called once")
	s.Require().Equal(1, s.postRetryInterceptor.called, "post-retry interceptor should be called once")
}

func (s *ChainedRetrySuite) TestUnaryWithChainedInterceptors_WithRetry() {
	s.srv.resetFailingConfiguration(2, codes.Unavailable, noSleep)
	_, err := s.Client.Ping(s.SimpleCtx(), testpb.GoodPing, WithMax(2))
	s.Require().NoError(err, "the second invocation should succeed")
	s.Require().EqualValues(2, s.srv.requestCount(), "two requests should have been made")
	s.Require().Equal(1, s.preRetryInterceptor.called, "pre-retry interceptor should be called once")
	s.Require().Equal(2, s.postRetryInterceptor.called, "post-retry interceptor should be called twice")
}

func (s *ChainedRetrySuite) TestStreamWithChainedInterceptors_NoFailure() {
	stream, err := s.Client.PingList(s.SimpleCtx(), testpb.GoodPingList, WithMax(2))
	s.Require().NoError(err, "the invocation should succeed")
	_, err = stream.Recv()
	s.Require().NoError(err, "the Recv should succeed")
	s.Require().EqualValues(1, s.srv.requestCount(), "one request should have been made")
	s.Require().Equal(1, s.preRetryInterceptor.called, "pre-retry interceptor should be called once")
	s.Require().Equal(1, s.postRetryInterceptor.called, "post-retry interceptor should be called once")
}

func (s *ChainedRetrySuite) TestStreamWithChainedInterceptors_WithRetry() {
	s.srv.resetFailingConfiguration(2, codes.Unavailable, noSleep)
	stream, err := s.Client.PingList(s.SimpleCtx(), testpb.GoodPingList, WithMax(2))
	s.Require().NoError(err, "the second invocation should succeed")
	_, err = stream.Recv()
	s.Require().NoError(err, "the Recv should succeed")
	s.Require().EqualValues(2, s.srv.requestCount(), "two requests should have been made")
	s.Require().Equal(1, s.preRetryInterceptor.called, "pre-retry interceptor should be called once")
	s.Require().Equal(2, s.postRetryInterceptor.called, "post-retry interceptor should be called twice")
}

func TestJitterUp(t *testing.T) {
	// Arguments to jitterup.
	duration := 10 * time.Second
	variance := 0.10

	// Bound to check.
	max := 11000 * time.Millisecond
	min := 9000 * time.Millisecond
	high := scaleDuration(max, 0.98)
	low := scaleDuration(min, 1.02)

	highCount := 0
	lowCount := 0

	for i := 0; i < 1000; i++ {
		out := jitterUp(duration, variance)
		assert.LessOrEqual(t, out, max, "value %s must be <= %s", out, max)
		assert.GreaterOrEqual(t, out, min, "value %s must be >= %s", out, min)

		if out > high {
			highCount++
		}
		if out < low {
			lowCount++
		}
	}

	assert.NotEqual(t, 0, highCount, "at least one sample should reach to >%s", high)
	assert.NotEqual(t, 0, lowCount, "at least one sample should to <%s", low)
}

type failingClientStream struct {
	RecvMsgErr error
}

func (s *failingClientStream) Header() (metadata.MD, error) {
	return nil, nil
}

func (s *failingClientStream) Trailer() metadata.MD {
	return nil
}

func (s *failingClientStream) CloseSend() error {
	return nil
}

func (s *failingClientStream) Context() context.Context {
	return context.Background()
}

func (s *failingClientStream) SendMsg(m any) error {
	return nil
}

func (s *failingClientStream) RecvMsg(m any) error {
	return s.RecvMsgErr
}

type contextClientStream struct {
	*failingClientStream
	ctx context.Context
}

func (s *contextClientStream) Context() context.Context {
	return s.ctx
}

func TestStreamClientInterceptorConcurrentContextAndRetry(t *testing.T) {
	t.Parallel()

	type streamContextKey struct{}

	const maxAttempts = 1000

	attempts := 0
	recvErr := status.Error(codes.Unavailable, "retry stream")
	streamer := func(ctx context.Context, _ *grpc.StreamDesc, _ *grpc.ClientConn, _ string, _ ...grpc.CallOption) (grpc.ClientStream, error) {
		attempts++

		return &contextClientStream{
			failingClientStream: &failingClientStream{RecvMsgErr: recvErr},
			ctx:                 context.WithValue(ctx, streamContextKey{}, attempts),
		}, nil
	}

	interceptor := StreamClientInterceptor(WithMax(maxAttempts), WithBackoff(BackoffLinear(0)))

	stream, err := interceptor(t.Context(), &grpc.StreamDesc{ServerStreams: true}, nil, "/test/stream", streamer)
	require.NoError(t, err)

	_, err = stream.Header()
	require.NoError(t, err)
	require.Equal(t, 1, stream.Context().Value(streamContextKey{}))

	contextReadDone := make(chan struct{})
	go func() {
		defer close(contextReadDone)

		for range maxAttempts * 10 {
			if stream.Context().Value(streamContextKey{}) == nil {
				t.Error("Context lost the underlying stream context")
				return
			}
		}
	}()

	err = stream.RecvMsg(nil)
	<-contextReadDone

	require.ErrorIs(t, err, recvErr)
	require.Equal(t, maxAttempts, attempts)
	require.Equal(t, maxAttempts, stream.Context().Value(streamContextKey{}))
}

func TestStreamClientInterceptorAttemptMetadata(t *testing.T) {
	retryCount := 5
	attempt := 0
	recvMsgErr := status.Error(codes.Unavailable, "unavailable")

	var testStreamer grpc.Streamer = func(
		ctx context.Context,
		desc *grpc.StreamDesc,
		cc *grpc.ClientConn,
		method string,
		opts ...grpc.CallOption,
	) (grpc.ClientStream, error) {
		if attempt > 0 {
			md, ok := metadata.FromOutgoingContext(ctx)
			require.True(t, ok)

			raw := md.Get(AttemptMetadataKey)
			require.Len(t, raw, 1)

			attemptMetadataValue, err := strconv.Atoi(raw[0])
			require.NoError(t, err)

			require.Equal(t, attempt, attemptMetadataValue)
		}

		attempt++

		return &failingClientStream{
			RecvMsgErr: recvMsgErr,
		}, nil
	}

	waiter := &waitRecorder{}
	streamClientInterceptor := StreamClientInterceptor(WithCodes(codes.Unavailable), WithMax(uint(retryCount)), withWaitFunc(waiter.waitFunc))
	clientStream, err := streamClientInterceptor(context.Background(), &grpc.StreamDesc{}, nil, "some_method", testStreamer)
	require.NoError(t, err)

	err = clientStream.RecvMsg(nil)
	require.ErrorIs(t, err, recvMsgErr)

	require.Equal(t, retryCount, attempt)
}

func retryInfoErr(t *testing.T, delay time.Duration) error {
	st, err := status.New(codes.Unavailable, "try later").WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(delay)})
	require.NoError(t, err)
	return st.Err()
}

func TestUnaryClientInterceptorRespectsRetryInfo(t *testing.T) {
	const delay = 100 * time.Millisecond
	calls := 0
	invoker := func(context.Context, string, any, any, *grpc.ClientConn, ...grpc.CallOption) error {
		calls++
		if calls == 1 {
			return retryInfoErr(t, delay)
		}
		return nil
	}

	waiter := &waitRecorder{}
	interceptor := UnaryClientInterceptor(WithMax(2), WithBackoff(BackoffLinear(0)), withWaitFunc(waiter.waitFunc))
	err := interceptor(t.Context(), "/test/unary", nil, nil, nil, invoker)
	require.NoError(t, err)
	require.Equal(t, 2, calls)
	require.Equal(t, []time.Duration{delay}, waiter.waits)
}

func TestStreamClientInterceptorRespectsRetryInfo(t *testing.T) {
	const delay = 100 * time.Millisecond
	recvErr := retryInfoErr(t, delay)
	attempts := 0
	streamer := func(context.Context, *grpc.StreamDesc, *grpc.ClientConn, string, ...grpc.CallOption) (grpc.ClientStream, error) {
		attempts++
		if attempts == 1 {
			return &failingClientStream{RecvMsgErr: recvErr}, nil
		}
		return &failingClientStream{RecvMsgErr: io.EOF}, nil
	}

	waiter := &waitRecorder{}
	interceptor := StreamClientInterceptor(WithMax(2), WithBackoff(BackoffLinear(0)), withWaitFunc(waiter.waitFunc))
	stream, err := interceptor(t.Context(), &grpc.StreamDesc{ServerStreams: true}, nil, "/test/stream", streamer)
	require.NoError(t, err)

	require.ErrorIs(t, stream.RecvMsg(nil), io.EOF)
	require.Equal(t, 2, attempts)
	require.Equal(t, []time.Duration{delay}, waiter.waits)
}

func TestDefaultWait(t *testing.T) {
	require.NoError(t, defaultWait(t.Context(), time.Millisecond))

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	err := defaultWait(ctx, time.Hour)
	require.Equal(t, codes.DeadlineExceeded, status.Code(err))
}

func TestStreamClientInterceptorReportsLatestReconnectError(t *testing.T) {
	const delay = 100 * time.Millisecond
	recvErr := status.Error(codes.Unavailable, "stream broken")
	reconnectErr := retryInfoErr(t, delay)
	attempts := 0
	streamer := func(context.Context, *grpc.StreamDesc, *grpc.ClientConn, string, ...grpc.CallOption) (grpc.ClientStream, error) {
		attempts++
		if attempts == 1 {
			return &failingClientStream{RecvMsgErr: recvErr}, nil
		}
		return nil, reconnectErr
	}

	var callbackErrs []error
	interceptor := StreamClientInterceptor(
		WithMax(3),
		WithBackoff(BackoffLinear(0)),
		WithOnRetryCallback(func(_ context.Context, _ uint, err error) {
			callbackErrs = append(callbackErrs, err)
		}),
	)
	stream, err := interceptor(t.Context(), &grpc.StreamDesc{ServerStreams: true}, nil, "/test/stream", streamer)
	require.NoError(t, err)

	start := time.Now()
	err = stream.RecvMsg(nil)
	require.ErrorIs(t, err, reconnectErr)
	require.Equal(t, 3, attempts)
	require.Equal(t, []error{recvErr, reconnectErr}, callbackErrs)
	// The RetryInfo delay of the failed reconnect must be honoured before the next attempt.
	require.GreaterOrEqual(t, time.Since(start), delay)
}
