// Copyright (c) The go-grpc-middleware Authors.
// Licensed under the Apache License 2.0.

package prometheus

import (
	"context"
	"strings"
	"time"

	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors"
	"github.com/prometheus/client_golang/prometheus"
)

type reporter struct {
	clientMetrics   *ClientMetrics
	serverMetrics   *ServerMetrics
	typ             interceptors.GRPCType
	service, method string
	kind            Kind
	exemplar        prometheus.Labels
	contextLabels   []string
}

func (r *reporter) PostCall(err error, rpcDuration time.Duration) {
	// get status code from error
	status := FromError(err)
	code := status.Code()

	// perform handling of metrics from code
	switch r.kind {
	case KindServer:
		baseLabels := []string{string(r.typ), r.service, r.method, code.String()}
		allLabels := append(baseLabels, r.contextLabels...)
		r.incrementWithExemplar(r.serverMetrics.serverHandledCounter, allLabels...)
		if r.serverMetrics.serverHandledHistogram != nil {
			histLabels := []string{string(r.typ), r.service, r.method}
			allHistLabels := append(histLabels, r.contextLabels...)
			r.observeWithExemplar(r.serverMetrics.serverHandledHistogram, rpcDuration.Seconds(), allHistLabels...)
		}

	case KindClient:
		baseLabels := []string{string(r.typ), r.service, r.method, code.String()}
		allLabels := append(baseLabels, r.contextLabels...)
		r.incrementWithExemplar(r.clientMetrics.clientHandledCounter, allLabels...)
		if r.clientMetrics.clientHandledHistogram != nil {
			histLabels := []string{string(r.typ), r.service, r.method}
			allHistLabels := append(histLabels, r.contextLabels...)
			r.observeWithExemplar(r.clientMetrics.clientHandledHistogram, rpcDuration.Seconds(), allHistLabels...)
		}
	}
}

func (r *reporter) PostMsgSend(_ any, err error, sendDuration time.Duration) {
	switch r.kind {
	case KindServer:
		baseLabels := []string{string(r.typ), r.service, r.method}
		allLabels := append(baseLabels, r.contextLabels...)
		if err == nil {
			r.incrementWithExemplar(r.serverMetrics.serverStreamMsgSent, allLabels...)
		}
	case KindClient:
		baseLabels := []string{string(r.typ), r.service, r.method}
		allLabels := append(baseLabels, r.contextLabels...)
		if err == nil {
			r.incrementWithExemplar(r.clientMetrics.clientStreamMsgSent, allLabels...)
		}
		// Like the v1 go-grpc-prometheus, stream message histograms are only recorded for streaming RPCs.
		if r.typ != interceptors.Unary && r.clientMetrics.clientStreamSendHistogram != nil {
			r.observeWithExemplar(r.clientMetrics.clientStreamSendHistogram, sendDuration.Seconds(), allLabels...)
		}
	}
}

func (r *reporter) PostMsgReceive(_ any, err error, recvDuration time.Duration) {
	switch r.kind {
	case KindServer:
		baseLabels := []string{string(r.typ), r.service, r.method}
		allLabels := append(baseLabels, r.contextLabels...)
		if err == nil {
			r.incrementWithExemplar(r.serverMetrics.serverStreamMsgReceived, allLabels...)
		}
	case KindClient:
		baseLabels := []string{string(r.typ), r.service, r.method}
		allLabels := append(baseLabels, r.contextLabels...)
		if err == nil {
			r.incrementWithExemplar(r.clientMetrics.clientStreamMsgReceived, allLabels...)
		}
		if r.typ != interceptors.Unary && r.clientMetrics.clientStreamRecvHistogram != nil {
			r.observeWithExemplar(r.clientMetrics.clientStreamRecvHistogram, recvDuration.Seconds(), allLabels...)
		}
	}
}

type reportable struct {
	clientMetrics *ClientMetrics
	serverMetrics *ServerMetrics

	opts []Option
}

func (rep *reportable) ServerReporter(ctx context.Context, meta interceptors.CallMeta) (interceptors.Reporter, context.Context) {
	return rep.reporter(ctx, rep.serverMetrics, nil, meta, KindServer)
}

func (rep *reportable) ClientReporter(ctx context.Context, meta interceptors.CallMeta) (interceptors.Reporter, context.Context) {
	return rep.reporter(ctx, nil, rep.clientMetrics, meta, KindClient)
}

func (rep *reportable) reporter(ctx context.Context, sm *ServerMetrics, cm *ClientMetrics, meta interceptors.CallMeta, kind Kind) (interceptors.Reporter, context.Context) {
	var c config
	c.apply(rep.opts)
	r := &reporter{
		clientMetrics: cm,
		serverMetrics: sm,
		typ:           meta.Typ,
		service:       validLabelValue(meta.Service),
		method:        validLabelValue(meta.Method),
		kind:          kind,
	}
	if c.exemplarFn != nil {
		r.exemplar = c.exemplarFn(ctx)
	}

	var contextLabelNames []string
	if kind == KindServer && sm != nil {
		contextLabelNames = sm.contextLabelNames
	} else if kind == KindClient && cm != nil {
		contextLabelNames = cm.contextLabelNames
	}

	// Always provide a value for every configured context label, so the label cardinality matches
	// the metrics even when no WithLabelsFromContext option was passed to the interceptor.
	r.contextLabels = make([]string, len(contextLabelNames))
	if c.labelsFn != nil {
		contextLabelMap := c.labelsFn(ctx)
		// Extract context label values in the order defined by the metrics.
		// Labels missing from the context keep the empty string value.
		for i, labelName := range contextLabelNames {
			r.contextLabels[i] = validLabelValue(contextLabelMap[labelName])
		}
	}

	switch kind {
	case KindClient:
		baseLabels := []string{string(r.typ), r.service, r.method}
		allLabels := append(baseLabels, r.contextLabels...)
		r.incrementWithExemplar(r.clientMetrics.clientStartedCounter, allLabels...)
	case KindServer:
		baseLabels := []string{string(r.typ), r.service, r.method}
		allLabels := append(baseLabels, r.contextLabels...)
		r.incrementWithExemplar(r.serverMetrics.serverStartedCounter, allLabels...)
	}
	return r, ctx
}

// validLabelValue replaces invalid UTF-8 in a label value, because WithLabelValues panics on it.
// The method name reaches the interceptor exactly as the client sent it when the server has a
// grpc.UnknownServiceHandler, and context labels are often filled from request metadata.
func validLabelValue(v string) string {
	return strings.ToValidUTF8(v, "\uFFFD")
}

func (r *reporter) incrementWithExemplar(c *prometheus.CounterVec, lvals ...string) {
	c.WithLabelValues(lvals...).(prometheus.ExemplarAdder).AddWithExemplar(1, r.exemplar)
}

func (r *reporter) observeWithExemplar(h *prometheus.HistogramVec, value float64, lvals ...string) {
	h.WithLabelValues(lvals...).(prometheus.ExemplarObserver).ObserveWithExemplar(value, r.exemplar)
}
