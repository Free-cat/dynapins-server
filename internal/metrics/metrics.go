// Package metrics defines the Prometheus instruments exposed by the server.
//
// The instruments are registered on the default Prometheus registry, which is
// what promhttp.Handler() serves from GET /metrics.
//
// Domain names are deliberately never used as label values: they are
// unbounded (a client controls the ?domain= query parameter) and would let an
// attacker explode series cardinality. Only bounded dimensions such as the
// HTTP status code are used as labels.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// PinsRequestsTotal counts GET /v1/pins requests by HTTP status code.
	PinsRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dynapins_pins_requests_total",
		Help: "Total number of GET /v1/pins requests, labelled by HTTP status code.",
	}, []string{"status"})

	// PinsRequestDuration observes how long GET /v1/pins requests take.
	PinsRequestDuration = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "dynapins_pins_request_duration_seconds",
		Help:    "Wall-clock time spent serving GET /v1/pins requests.",
		Buckets: prometheus.DefBuckets,
	})

	// CertCacheHits counts certificate lookups served from the cache.
	CertCacheHits = promauto.NewCounter(prometheus.CounterOpts{
		Name: "dynapins_cert_cache_hits_total",
		Help: "Total number of certificate cache hits.",
	})

	// CertCacheMisses counts certificate lookups that had to reach the network
	// (including lookups made while caching is disabled).
	CertCacheMisses = promauto.NewCounter(prometheus.CounterOpts{
		Name: "dynapins_cert_cache_misses_total",
		Help: "Total number of certificate cache misses.",
	})

	// CertFetchErrors counts certificate retrieval attempts that failed.
	CertFetchErrors = promauto.NewCounter(prometheus.CounterOpts{
		Name: "dynapins_cert_fetch_errors_total",
		Help: "Total number of certificate retrieval failures.",
	})

	// CertExpiryDays observes the remaining validity of the leaf certificate
	// on each successful fetch. It has no domain label: bucket counts are enough
	// to alert on certificates approaching expiry without unbounded cardinality.
	CertExpiryDays = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "dynapins_cert_expiry_days",
		Help:    "Remaining validity of the fetched leaf certificate, in days.",
		Buckets: []float64{1, 3, 7, 14, 30, 60, 90, 180, 365},
	})

	// PinsRateLimited counts /v1/pins requests rejected by the per-IP limiter.
	PinsRateLimited = promauto.NewCounter(prometheus.CounterOpts{
		Name: "dynapins_pins_rate_limited_total",
		Help: "Total number of /v1/pins requests rejected by the rate limiter.",
	})
)
