// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"io"
	"net/http"
	"strings"

	libhttp "github.com/bborbe/http"
	"github.com/prometheus/client_golang/prometheus"
)

// Rate-limit bucket values reported on the github_api_* counters.
const (
	githubAPIBucketSearch  = "search"
	githubAPIBucketGraphQL = "graphql"
	githubAPIBucketCore    = "core"
)

// Call outcome values reported on github_api_calls_total.
const (
	githubAPIOutcomeSuccess = "success"
	githubAPIOutcomeError   = "error"
)

// Rate-limit class values reported on github_api_rate_limited_total. The class
// is read from the response with the shared bborbe/http classifier;
// unclassified is the fallback when the response carries no recognizable limit
// signal.
const (
	githubAPIRateLimitClassPrimary      = "primary"
	githubAPIRateLimitClassSecondary    = "secondary"
	githubAPIRateLimitClassUnclassified = "unclassified"
)

// githubAPIRateLimitClasses lists every class value pre-initialised to zero.
var githubAPIRateLimitClasses = []string{
	githubAPIRateLimitClassPrimary,
	githubAPIRateLimitClassSecondary,
	githubAPIRateLimitClassUnclassified,
}

// rateLimitClass classifies resp with the shared GitHub rate-limit rule
// (bborbe/http ClassifyRateLimitResponse). The response body is read into a
// copy and restored so the caller still reads the full body.
func rateLimitClass(resp *http.Response) string {
	switch libhttp.ClassifyRateLimitResponse(resp, readAndRestoreBody(resp)) {
	case libhttp.RateLimitClassPrimary:
		return githubAPIRateLimitClassPrimary
	case libhttp.RateLimitClassSecondary:
		return githubAPIRateLimitClassSecondary
	default:
		return githubAPIRateLimitClassUnclassified
	}
}

// readAndRestoreBody reads resp.Body to EOF and replaces it with a fresh
// reader over the same bytes, so the caller still reads the full body.
func readAndRestoreBody(resp *http.Response) []byte {
	if resp == nil || resp.Body == nil {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return nil
	}
	return body
}

// githubAPIServiceName identifies this watcher as the origin of the
// cross-service github_api_* counters.
const githubAPIServiceName = "github-dark-factory-watcher"

// GitHubAPIBucket returns the GitHub rate-limit bucket a request spends,
// derived from the request path only: /search/ and /api/v3/search/ are
// "search", /graphql and /api/graphql are "graphql", everything else is
// "core". A nil request or URL is "core".
//
// The bucket must never be read from a response header. X-RateLimit-Resource
// belongs to the response and arrives only after the call, so deriving the
// bucket from it (or from state left by a previous response) misattributes
// interleaved search and core calls to whichever bucket answered last.
func GitHubAPIBucket(req *http.Request) string {
	if req == nil || req.URL == nil {
		return githubAPIBucketCore
	}
	path := req.URL.Path
	switch {
	case strings.HasPrefix(path, "/search/"), strings.HasPrefix(path, "/api/v3/search/"):
		return githubAPIBucketSearch
	case path == "/graphql", path == "/api/graphql":
		return githubAPIBucketGraphQL
	default:
		return githubAPIBucketCore
	}
}

//counterfeiter:generate -o ../mocks/github_api_metrics.go --fake-name GitHubAPIMetrics . GitHubAPIMetrics

// GitHubAPIMetrics records per-caller GitHub API counters. The service,
// credential and cluster labels are bound at construction.
type GitHubAPIMetrics interface {
	// IncGitHubAPICall counts one round trip. outcome: "success", "error".
	IncGitHubAPICall(bucket string, outcome string)
	// IncGitHubAPIRateLimited counts one rate-limited response. class: "unclassified".
	IncGitHubAPIRateLimited(bucket string, class string)
	// AddGitHubAPICalls adds delta to the call counter for bucket/outcome. A
	// run-once process uses it to carry the value a previous run already
	// pushed, so the pushed series stays cumulative across runs.
	AddGitHubAPICalls(bucket string, outcome string, delta float64)
	// AddGitHubAPIRateLimited adds delta to the rate-limited counter for
	// bucket/class.
	AddGitHubAPIRateLimited(bucket string, class string, delta float64)
}

// NewGitHubAPIMetrics returns a GitHubAPIMetrics registered against the given
// registerer. Passing nil resolves to prometheus.DefaultRegisterer
// (production long-running mode); the run-once path passes a fresh registry
// that is pushed to the pushgateway at exit, and tests pass
// prometheus.NewRegistry() so repeated construction does not panic with a
// duplicate registration.
//
// Every series is stamped with the constant service name, the given credential
// and the given cluster. credential is the GitHub App id as a decimal string;
// it must never be a token or any other secret. Every bounded label
// combination is pre-initialised to zero so alert rules see a flat zero from
// startup rather than missing data.
func NewGitHubAPIMetrics(
	registerer prometheus.Registerer,
	credential string,
	cluster string,
) GitHubAPIMetrics {
	if registerer == nil {
		registerer = prometheus.DefaultRegisterer
	}
	m := &githubAPIMetrics{
		credential: credential,
		cluster:    cluster,
		// The github_api_* counters are shared cross-service metric names: the
		// service label carries the origin, so they intentionally have no
		// github_dark_factory_watcher_ prefix.
		callsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "github_api_calls_total",
			Help: "Total GitHub API HTTP round trips, counted once per call at the transport including transport errors, by service, credential, rate-limit bucket, outcome and cluster. The bucket is derived from the request path (search, graphql or core), never from a response header; outcome is success for a status below 400 and error otherwise.",
		}, []string{"service", "credential", "bucket", "outcome", "cluster"}),
		rateLimitedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "github_api_rate_limited_total",
			Help: "Total GitHub API responses rejected by rate limiting, by service, credential, request-path bucket, class and cluster. Counted when the status is 429, or 403 with X-RateLimit-Remaining: 0 or a Retry-After header; class is primary, secondary or unclassified from the shared bborbe/http classifier.",
		}, []string{"service", "credential", "bucket", "class", "cluster"}),
	}
	registerer.MustRegister(m.callsTotal, m.rateLimitedTotal)
	for _, bucket := range []string{
		githubAPIBucketSearch,
		githubAPIBucketGraphQL,
		githubAPIBucketCore,
	} {
		for _, outcome := range []string{githubAPIOutcomeSuccess, githubAPIOutcomeError} {
			m.callsTotal.WithLabelValues(
				githubAPIServiceName,
				credential,
				bucket,
				outcome,
				cluster,
			).Add(0)
		}
		for _, class := range githubAPIRateLimitClasses {
			m.rateLimitedTotal.WithLabelValues(
				githubAPIServiceName,
				credential,
				bucket,
				class,
				cluster,
			).Add(0)
		}
	}
	return m
}

type githubAPIMetrics struct {
	callsTotal       *prometheus.CounterVec
	rateLimitedTotal *prometheus.CounterVec
	credential       string
	cluster          string
}

func (m *githubAPIMetrics) IncGitHubAPICall(bucket string, outcome string) {
	m.callsTotal.WithLabelValues(
		githubAPIServiceName,
		m.credential,
		bucket,
		outcome,
		m.cluster,
	).Inc()
}

func (m *githubAPIMetrics) IncGitHubAPIRateLimited(bucket string, class string) {
	m.rateLimitedTotal.WithLabelValues(
		githubAPIServiceName,
		m.credential,
		bucket,
		class,
		m.cluster,
	).Inc()
}

func (m *githubAPIMetrics) AddGitHubAPICalls(bucket string, outcome string, delta float64) {
	m.callsTotal.WithLabelValues(
		githubAPIServiceName,
		m.credential,
		bucket,
		outcome,
		m.cluster,
	).Add(delta)
}

func (m *githubAPIMetrics) AddGitHubAPIRateLimited(bucket string, class string, delta float64) {
	m.rateLimitedTotal.WithLabelValues(
		githubAPIServiceName,
		m.credential,
		bucket,
		class,
		m.cluster,
	).Add(delta)
}

// githubAPIMetricsTransport wraps an http.RoundTripper and counts every round
// trip into the per-caller github_api_* counters, attributing the call to a
// rate-limit bucket derived from the request path. A nil metrics disables the
// counters.
type githubAPIMetricsTransport struct {
	inner   http.RoundTripper
	metrics GitHubAPIMetrics
}

func (t *githubAPIMetricsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.inner.RoundTrip(req)
	t.recordCall(req, resp, err)
	return resp, err
}

// recordCall counts the round trip. It runs before any early return so
// transport errors are counted too.
func (t *githubAPIMetricsTransport) recordCall(
	req *http.Request,
	resp *http.Response,
	err error,
) {
	if t.metrics == nil {
		return
	}
	bucket := GitHubAPIBucket(req)
	if err != nil || resp == nil {
		t.metrics.IncGitHubAPICall(bucket, githubAPIOutcomeError)
		return
	}
	outcome := githubAPIOutcomeSuccess
	if resp.StatusCode >= 400 {
		outcome = githubAPIOutcomeError
	}
	t.metrics.IncGitHubAPICall(bucket, outcome)
	if isRateLimitedResponse(resp) {
		t.metrics.IncGitHubAPIRateLimited(bucket, rateLimitClass(resp))
	}
}

// isRateLimitedResponse reports whether a response was rejected by GitHub rate
// limiting: 429, or 403 with the quota-exhausted or retry-after signal. It
// reads headers only; the response body belongs to the non-2xx logger.
func isRateLimitedResponse(resp *http.Response) bool {
	if resp.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if resp.StatusCode != http.StatusForbidden {
		return false
	}
	return resp.Header.Get("X-RateLimit-Remaining") == "0" ||
		resp.Header.Get("Retry-After") != ""
}
