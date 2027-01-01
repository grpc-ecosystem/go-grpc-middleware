// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

package interceptors

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/grpc-ecosystem/go-grpc-middleware/v2/testing/testpb"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

type mockReport struct {
	CallMeta

	postCalls       []error
	postMsgSends    []error
	postMsgReceives []error
}

type mockReportable struct {
	m    sync.Mutex
	curr *mockReport

	reports []*mockReport
}

// Equal replaces require.Equal as google.golang.org/grpc/status errors are not easily comparable.
func (m *mockReportable) Equal(t *testing.T, expected []*mockReport) {
	t.Helper()

	require.Len(t, expected, len(m.reports))
	for i, e := range m.reports {
		require.Equal(t, expected[i].Typ, e.Typ, "%v", i)
		require.Equal(t, expected[i].Service, e.Service, "%v", i)
		require.Equal(t, expected[i].Method, e.Method, "%v", i)

		require.Len(t, expected[i].postCalls, len(e.postCalls), "%v", i)
		for k, err := range e.postCalls {
			if expected[i].postCalls[k] == nil {
				require.NoError(t, err)
				continue
			}
			require.EqualError(t, err, expected[i].postCalls[k].Error(), "%v %v", i, k)
		}
		require.Len(t, expected[i].postMsgSends, len(e.postMsgSends), "%v", i)
		for k, err := range e.postMsgSends {
			if expected[i].postMsgSends[k] == nil {
				require.NoError(t, err)
				continue
			}
			require.Equal(t, expected[i].postMsgSends[k].Error(), err.Error(), "%v %v", i, k)
		}
		require.Len(t, expected[i].postMsgReceives, len(e.postMsgReceives), "%v", i)
		for k, err := range e.postMsgReceives {
			if expected[i].postMsgReceives[k] == nil {
				require.NoError(t, err)
				continue
			}
			require.Equal(t, expected[i].postMsgReceives[k].Error(), err.Error(), "%v %v", i, k)
		}

	}
}

func (m *mockReportable) requireOneReportWithRetry(ctx context.Context, t *testing.T, expected *mockReport) {
	for {
		select {
		case <-ctx.Done():
			t.Fatal("timeout waiting for mockReport")
		case <-time.After(200 * time.Millisecond):
		}

		m.m.Lock()
		if len(m.reports) == 0 {
			m.m.Unlock()
			continue
		}
		defer m.m.Unlock()
		break
	}
	// Even without reading, we should get initial mockReport.
	m.Equal(t, []*mockReport{expected})
}

// completions returns the errors PostCall got for the current call so far.
func (m *mockReportable) completions() []error {
	m.m.Lock()
	defer m.m.Unlock()
	return append([]error(nil), m.curr.postCalls...)
}

// mockReporter reports a single call. A canceled stream reports its completion in the background, possibly when the next
// call has already started, so it must not rely on mockReportable.curr.
type mockReporter struct {
	*mockReportable
	report *mockReport
}

func (m mockReporter) PostCall(err error, _ time.Duration) {
	m.m.Lock()
	defer m.m.Unlock()
	m.report.postCalls = append(m.report.postCalls, err)
}

func (m mockReporter) PostMsgSend(_ any, err error, _ time.Duration) {
	m.m.Lock()
	defer m.m.Unlock()
	m.report.postMsgSends = append(m.report.postMsgSends, err)
}

func (m mockReporter) PostMsgReceive(_ any, err error, _ time.Duration) {
	m.m.Lock()
	defer m.m.Unlock()
	m.report.postMsgReceives = append(m.report.postMsgReceives, err)
}

func (m *mockReportable) ClientReporter(ctx context.Context, c CallMeta) (Reporter, context.Context) {
	m.curr = &mockReport{CallMeta: c}
	m.reports = append(m.reports, m.curr)
	return mockReporter{mockReportable: m, report: m.curr}, ctx
}

func (m *mockReportable) ServerReporter(ctx context.Context, c CallMeta) (Reporter, context.Context) {
	m.curr = &mockReport{CallMeta: c}
	m.reports = append(m.reports, m.curr)
	return mockReporter{mockReportable: m, report: m.curr}, ctx
}

func TestClientInterceptorSuite(t *testing.T) {
	suite.Run(t, &ClientInterceptorTestSuite{})
}

type ClientInterceptorTestSuite struct {
	suite.Suite

	serverListener net.Listener
	server         *grpc.Server
	clientConn     *grpc.ClientConn
	testClient     testpb.TestServiceClient
	ctx            context.Context
	cancel         context.CancelFunc

	mock *mockReportable

	stopped chan error
}

func (s *ClientInterceptorTestSuite) SetupSuite() {
	var err error
	s.stopped = make(chan error)
	s.mock = &mockReportable{}

	s.serverListener, err = net.Listen("tcp", "127.0.0.1:0")
	s.Require().NoError(err, "must be able to allocate a port for serverListener")

	s.server = grpc.NewServer()
	testpb.RegisterTestServiceServer(s.server, &testpb.TestPingService{})

	go func() {
		defer close(s.stopped)
		s.stopped <- s.server.Serve(s.serverListener)
	}()

	// This is the point where we hook up the interceptor.
	s.clientConn, err = grpc.NewClient(
		s.serverListener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(UnaryClientInterceptor(s.mock)),
		grpc.WithStreamInterceptor(StreamClientInterceptor(s.mock)),
	)
	s.Require().NoError(err, "must not error on client Dial")
	s.testClient = testpb.NewTestServiceClient(s.clientConn)
}

func (s *ClientInterceptorTestSuite) SetupTest() {
	select {
	case err := <-s.stopped:
		s.T().Fatal("gRPC server stopped prematurely", err)
	default:
	}

	// Make all RPC calls last at most 2 sec, meaning all async issues or deadlock will not kill tests.
	s.ctx, s.cancel = context.WithTimeout(context.TODO(), 2*time.Second)
	s.mock.reports = s.mock.reports[:0]
}

func (s *ClientInterceptorTestSuite) TearDownSuite() {
	if s.serverListener != nil {
		s.server.Stop()
		s.T().Logf("stopped grpc.Server at: %v", s.serverListener.Addr().String())
		_ = s.serverListener.Close()
	}
	if s.clientConn != nil {
		_ = s.clientConn.Close()
	}
	<-s.stopped
}

func (s *ClientInterceptorTestSuite) TearDownTest() {
	s.cancel()
}

func (s *ClientInterceptorTestSuite) TestUnaryReporting() {
	_, err := s.testClient.PingEmpty(s.ctx, &testpb.PingEmptyRequest{}) // should return with code=OK
	s.Require().NoError(err)
	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:        CallMeta{Typ: Unary, Service: testpb.TestServiceFullName, Method: "PingEmpty"},
		postCalls:       []error{nil},
		postMsgReceives: []error{nil},
		postMsgSends:    []error{nil},
	}})
	s.mock.reports = s.mock.reports[:0] // Reset.

	_, err = s.testClient.PingError(s.ctx, &testpb.PingErrorRequest{ErrorCodeReturned: uint32(codes.FailedPrecondition)}) // should return with code=FailedPrecondition
	s.Require().Error(err)
	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:        CallMeta{Typ: Unary, Service: testpb.TestServiceFullName, Method: "PingError"},
		postCalls:       []error{status.Error(codes.FailedPrecondition, "Userspace error")},
		postMsgReceives: []error{status.Error(codes.FailedPrecondition, "Userspace error")},
		postMsgSends:    []error{nil},
	}})
}

func (s *ClientInterceptorTestSuite) TestStartedListReporting() {
	_, err := s.testClient.PingList(s.ctx, &testpb.PingListRequest{})
	s.Require().NoError(err)

	// Even without reading, we should get initial mockReport.
	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:     CallMeta{Typ: ServerStream, Service: testpb.TestServiceFullName, Method: "PingList"},
		postMsgSends: []error{nil},
	}})

	_, err = s.testClient.PingList(s.ctx, &testpb.PingListRequest{ErrorCodeReturned: uint32(codes.FailedPrecondition)})
	s.Require().NoError(err, "PingList must not fail immediately")

	// Even without reading, we should get initial mockReport.
	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:     CallMeta{Typ: ServerStream, Service: testpb.TestServiceFullName, Method: "PingList"},
		postMsgSends: []error{nil},
	}, {
		CallMeta:     CallMeta{Typ: ServerStream, Service: testpb.TestServiceFullName, Method: "PingList"},
		postMsgSends: []error{nil},
	}})
}

func (s *ClientInterceptorTestSuite) TestListReporting() {
	ss, err := s.testClient.PingList(s.ctx, &testpb.PingListRequest{})
	s.Require().NoError(err)

	// Do a read, just for kicks.
	count := 0
	for {
		_, err = ss.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		s.Require().NoError(err, "reading pingList shouldn't fail")
		count++
	}
	s.Require().Equal(testpb.ListResponseCount, count, "Number of received msg on the wire must match")

	// Reading past EOF is another receive attempt, not another completed RPC.
	_, err = ss.Recv()
	s.Require().ErrorIs(err, io.EOF)
	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:        CallMeta{Typ: ServerStream, Service: testpb.TestServiceFullName, Method: "PingList"},
		postCalls:       []error{nil},
		postMsgReceives: append(make([]error, testpb.ListResponseCount), io.EOF, io.EOF),
		postMsgSends:    []error{nil},
	}})
	s.mock.reports = s.mock.reports[:0] // Reset.

	ss, err = s.testClient.PingList(s.ctx, &testpb.PingListRequest{ErrorCodeReturned: uint32(codes.FailedPrecondition)})
	s.Require().NoError(err, "PingList must not fail immediately")

	// Do a read, just to propagate errors.
	_, err = ss.Recv()
	s.Require().Error(err)
	st, _ := status.FromError(err)
	s.Require().Equal(codes.FailedPrecondition, st.Code(), "Recv must return FailedPrecondition, otherwise the test is wrong")

	// Next same.
	_, err = ss.Recv()
	s.Require().Error(err)
	st, _ = status.FromError(err)
	s.Require().Equal(codes.FailedPrecondition, st.Code(), "Recv must return FailedPrecondition, otherwise the test is wrong")

	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:        CallMeta{Typ: ServerStream, Service: testpb.TestServiceFullName, Method: "PingList"},
		postCalls:       []error{status.Error(codes.FailedPrecondition, "foobar")},
		postMsgReceives: []error{status.Error(codes.FailedPrecondition, "foobar"), status.Error(codes.FailedPrecondition, "foobar")},
		postMsgSends:    []error{nil},
	}})
}

func (s *ClientInterceptorTestSuite) TestCanceledListReporting() {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	ss, err := s.testClient.PingList(ctx, &testpb.PingListRequest{})
	s.Require().NoError(err)
	_, err = ss.Recv()
	s.Require().NoError(err)

	// Canceling the context is a valid way to end a stream, no further receive is needed.
	cancel()
	s.Require().Eventually(func() bool { return len(s.mock.completions()) == 1 }, time.Second, time.Millisecond)
	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:        CallMeta{Typ: ServerStream, Service: testpb.TestServiceFullName, Method: "PingList"},
		postCalls:       []error{status.Error(codes.Canceled, "context canceled")},
		postMsgReceives: []error{nil},
		postMsgSends:    []error{nil},
	}})
}

func (s *ClientInterceptorTestSuite) TestExpiredListReporting() {
	ctx, cancel := context.WithTimeout(s.ctx, 500*time.Millisecond)
	defer cancel()
	ss, err := s.testClient.PingList(ctx, &testpb.PingListRequest{})
	s.Require().NoError(err)

	// A slow caller still gets the messages and the status that arrived before the deadline.
	<-ctx.Done()
	time.Sleep(20 * time.Millisecond) // Give a wrong report the time to arrive.
	for err == nil {
		_, err = ss.Recv()
	}
	s.Require().ErrorIs(err, io.EOF)
	s.Require().Equal([]error{nil}, s.mock.completions())
}

func (s *ClientInterceptorTestSuite) TestSendErrorReporting() {
	ss, err := s.testClient.PingStream(s.ctx, grpc.MaxCallSendMsgSize(1))
	s.Require().NoError(err)

	// The client rejects the message and ends the stream, so the caller already has the status.
	err = ss.Send(&testpb.PingStreamRequest{Value: "too large"})
	s.Require().Equal(codes.ResourceExhausted, status.Code(err))
	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:     CallMeta{Typ: BidiStream, Service: testpb.TestServiceFullName, Method: "PingStream"},
		postCalls:    []error{err},
		postMsgSends: []error{err},
	}})
}

type closeSendErrorStream struct {
	grpc.ClientStream
	err error
}

func (s closeSendErrorStream) CloseSend() error  { return s.err }
func (s closeSendErrorStream) RecvMsg(any) error { return io.EOF }

func TestClientStreamCloseSendError(t *testing.T) {
	// A wrapped stream may fail CloseSend before the caller tries to receive.
	closeErr := status.Error(codes.Unavailable, "stream closed")
	streamer := func(context.Context, *grpc.StreamDesc, *grpc.ClientConn, string, ...grpc.CallOption) (grpc.ClientStream, error) {
		return closeSendErrorStream{err: closeErr}, nil
	}
	desc := &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}
	reporter := &mockReportable{}
	stream, err := StreamClientInterceptor(reporter)(t.Context(), desc, nil, "/test.Service/Stream", streamer)
	require.NoError(t, err)
	require.ErrorIs(t, stream.CloseSend(), closeErr)
	require.Equal(t, []error{closeErr}, reporter.curr.postCalls)

	require.ErrorIs(t, stream.RecvMsg(nil), io.EOF)
	require.Equal(t, []error{closeErr}, reporter.curr.postCalls)
	require.Equal(t, []error{io.EOF}, reporter.curr.postMsgReceives)
}

type recvStream struct {
	grpc.ClientStream
	recv func() error
}

func (s recvStream) SendMsg(any) error { return io.EOF }
func (s recvStream) RecvMsg(any) error { return s.recv() }

func TestClientStreamCompletionReportedOnce(t *testing.T) {
	newStream := func(t *testing.T, recv func() error) (grpc.ClientStream, *mockReportable, context.CancelFunc) {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		reporter := &mockReportable{}
		desc := &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}
		streamer := func(context.Context, *grpc.StreamDesc, *grpc.ClientConn, string, ...grpc.CallOption) (grpc.ClientStream, error) {
			return recvStream{recv: recv}, nil
		}
		stream, err := StreamClientInterceptor(reporter)(ctx, desc, nil, "/test.Service/Stream", streamer)
		require.NoError(t, err)
		return stream, reporter, cancel
	}

	t.Run("cancel after EOF", func(t *testing.T) {
		stream, reporter, cancel := newStream(t, func() error { return io.EOF })
		require.ErrorIs(t, stream.RecvMsg(nil), io.EOF)
		cancel()
		time.Sleep(20 * time.Millisecond) // Give a wrong second report the time to arrive.
		require.Equal(t, []error{nil}, reporter.completions())
	})
	t.Run("receive after cancel", func(t *testing.T) {
		canceled := status.Error(codes.Canceled, "context canceled")
		stream, reporter, cancel := newStream(t, func() error { return canceled })
		cancel()
		require.Eventually(t, func() bool { return len(reporter.completions()) == 1 }, time.Second, time.Millisecond)
		require.ErrorIs(t, stream.RecvMsg(nil), canceled)
		require.Len(t, reporter.completions(), 1)
		require.Equal(t, codes.Canceled, status.Code(reporter.completions()[0]))
	})
	t.Run("EOF from send leaves the status to receive", func(t *testing.T) {
		unavailable := status.Error(codes.Unavailable, "server went away")
		stream, reporter, _ := newStream(t, func() error { return unavailable })
		require.ErrorIs(t, stream.SendMsg(nil), io.EOF)
		require.Empty(t, reporter.completions())
		require.ErrorIs(t, stream.RecvMsg(nil), unavailable)
		require.Equal(t, []error{unavailable}, reporter.completions())
	})
	t.Run("cancel during receive", func(t *testing.T) {
		pending, release := make(chan struct{}), make(chan struct{})
		unavailable := status.Error(codes.Unavailable, "server went away")
		stream, reporter, cancel := newStream(t, func() error {
			close(pending)
			<-release
			return unavailable
		})
		done := make(chan error)
		go func() { done <- stream.RecvMsg(nil) }()
		<-pending
		cancel()
		time.Sleep(20 * time.Millisecond) // Give a wrong report the time to arrive.
		require.Empty(t, reporter.completions())
		close(release)
		require.ErrorIs(t, <-done, unavailable)
		require.Equal(t, []error{unavailable}, reporter.completions())
	})
}

func (s *ClientInterceptorTestSuite) TestBiStreamingReporting() {
	ss, err := s.testClient.PingStream(s.ctx)
	s.Require().NoError(err)

	wg := sync.WaitGroup{}
	defer func() {
		_ = ss.CloseSend()
		wg.Wait()
	}()

	count := 0
	wg.Add(1)
	go func() {
		defer wg.Done()
		for s.ctx.Err() == nil {

			_, err := ss.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if !s.Assert().NoError(err, "reading pingStream shouldn't fail") {
				break
			}
			count++
		}
	}()
	for i := 0; i < 100; i++ {
		s.Require().NoError(ss.Send(&testpb.PingStreamRequest{}), "sending shouldn't fail")
	}

	s.Require().NoError(ss.CloseSend())
	wg.Wait()

	s.Require().Equal(100, count, "Number of received msg on the wire must match")
	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:        CallMeta{Typ: BidiStream, Service: testpb.TestServiceFullName, Method: "PingStream"},
		postCalls:       []error{nil},
		postMsgReceives: append(make([]error, 100), io.EOF),
		postMsgSends:    make([]error, 100),
	}})
}

func (s *ClientInterceptorTestSuite) TestClientStream() {
	ss, err := s.testClient.PingClientStream(s.ctx)
	s.Require().NoError(err)

	defer func() {
		_, _ = ss.CloseAndRecv()
	}()

	for i := 0; i < 100; i++ {
		s.Require().NoError(ss.Send(&testpb.PingClientStreamRequest{}), "sending shouldn't fail")
	}

	_, err = ss.CloseAndRecv()
	s.Require().NoError(err)

	s.mock.Equal(s.T(), []*mockReport{{
		CallMeta:        CallMeta{Typ: ClientStream, Service: testpb.TestServiceFullName, Method: "PingClientStream"},
		postCalls:       []error{nil},
		postMsgReceives: []error{nil},
		postMsgSends:    make([]error, 100),
	}})
}
