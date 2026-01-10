// Package observability provides metrics and tracing for the application.
package observability

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/rs/zerolog/log"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/config"
)

// Metrics holds all Prometheus metrics for the application.
type Metrics struct {
	// Node power operations
	NodePowerOnTotal    *prometheus.CounterVec
	NodePowerOffTotal   *prometheus.CounterVec
	NodePowerOnErrors   *prometheus.CounterVec
	NodePowerOffErrors  *prometheus.CounterVec
	NodePowerOnDuration *prometheus.HistogramVec

	// PoE status
	PoEPortStatus      *prometheus.GaugeVec
	PoECheckTotal      *prometheus.CounterVec
	PoECheckErrors     *prometheus.CounterVec
	PoEStateMismatches *prometheus.CounterVec
	PoELastCheckTime   *prometheus.GaugeVec

	// Boot status
	NodeBootAttempts  *prometheus.CounterVec
	NodeBootSuccesses *prometheus.CounterVec
	NodeBootFailures  *prometheus.CounterVec
	NodeBootRetries   *prometheus.CounterVec
	NodeLastBootTime  *prometheus.GaugeVec

	// Node group info
	NodeGroupSize       *prometheus.GaugeVec
	NodeGroupNodesReady *prometheus.GaugeVec

	// gRPC metrics
	GRPCRequestsTotal   *prometheus.CounterVec
	GRPCRequestDuration *prometheus.HistogramVec
	GRPCRequestErrors   *prometheus.CounterVec

	registry *prometheus.Registry
	server   *http.Server
	mu       sync.Mutex
}

// NewMetrics creates and registers all metrics.
func NewMetrics() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
	}

	// Node power operations
	m.NodePowerOnTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_node_power_on_total",
			Help: "Total number of node power on operations",
		},
		[]string{"node", "group", "provider"},
	)

	m.NodePowerOffTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_node_power_off_total",
			Help: "Total number of node power off operations",
		},
		[]string{"node", "group", "provider"},
	)

	m.NodePowerOnErrors = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_node_power_on_errors_total",
			Help: "Total number of node power on errors",
		},
		[]string{"node", "group", "provider", "error_type"},
	)

	m.NodePowerOffErrors = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_node_power_off_errors_total",
			Help: "Total number of node power off errors",
		},
		[]string{"node", "group", "provider", "error_type"},
	)

	m.NodePowerOnDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "cluster-autoscaler-metal-provider_node_power_on_duration_seconds",
			Help:    "Duration of node power on operations",
			Buckets: prometheus.ExponentialBuckets(0.1, 2, 10),
		},
		[]string{"node", "group"},
	)

	// PoE status
	m.PoEPortStatus = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "cluster-autoscaler-metal-provider_poe_port_status",
			Help: "Current PoE port status (1=enabled, 0=disabled)",
		},
		[]string{"node", "port", "provider"},
	)

	m.PoECheckTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_poe_check_total",
			Help: "Total number of PoE status checks",
		},
		[]string{"node", "provider"},
	)

	m.PoECheckErrors = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_poe_check_errors_total",
			Help: "Total number of PoE check errors",
		},
		[]string{"node", "provider", "error_type"},
	)

	m.PoEStateMismatches = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_poe_state_mismatches_total",
			Help: "Total number of PoE state mismatches detected",
		},
		[]string{"node", "provider", "expected", "actual"},
	)

	m.PoELastCheckTime = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "cluster-autoscaler-metal-provider_poe_last_check_timestamp",
			Help: "Timestamp of last PoE check",
		},
		[]string{"node", "provider"},
	)

	// Boot status
	m.NodeBootAttempts = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_node_boot_attempts_total",
			Help: "Total number of node boot attempts",
		},
		[]string{"node", "group"},
	)

	m.NodeBootSuccesses = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_node_boot_successes_total",
			Help: "Total number of successful node boots",
		},
		[]string{"node", "group"},
	)

	m.NodeBootFailures = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_node_boot_failures_total",
			Help: "Total number of node boot failures",
		},
		[]string{"node", "group"},
	)

	m.NodeBootRetries = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_node_boot_retries_total",
			Help: "Total number of node boot retries",
		},
		[]string{"node", "group"},
	)

	m.NodeLastBootTime = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "cluster-autoscaler-metal-provider_node_last_boot_timestamp",
			Help: "Timestamp when node was last powered on",
		},
		[]string{"node", "group"},
	)

	// Node group info
	m.NodeGroupSize = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "cluster-autoscaler-metal-provider_node_group_size",
			Help: "Number of nodes in a group",
		},
		[]string{"group"},
	)

	m.NodeGroupNodesReady = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "cluster-autoscaler-metal-provider_node_group_nodes_ready",
			Help: "Number of ready nodes in a group",
		},
		[]string{"group"},
	)

	// gRPC metrics
	m.GRPCRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_grpc_requests_total",
			Help: "Total number of gRPC requests",
		},
		[]string{"method"},
	)

	m.GRPCRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "cluster-autoscaler-metal-provider_grpc_request_duration_seconds",
			Help:    "Duration of gRPC requests",
			Buckets: prometheus.ExponentialBuckets(0.001, 2, 15),
		},
		[]string{"method"},
	)

	m.GRPCRequestErrors = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "cluster-autoscaler-metal-provider_grpc_request_errors_total",
			Help: "Total number of gRPC request errors",
		},
		[]string{"method", "error_type"},
	)

	// Register all metrics
	m.registry.MustRegister(
		m.NodePowerOnTotal,
		m.NodePowerOffTotal,
		m.NodePowerOnErrors,
		m.NodePowerOffErrors,
		m.NodePowerOnDuration,
		m.PoEPortStatus,
		m.PoECheckTotal,
		m.PoECheckErrors,
		m.PoEStateMismatches,
		m.PoELastCheckTime,
		m.NodeBootAttempts,
		m.NodeBootSuccesses,
		m.NodeBootFailures,
		m.NodeBootRetries,
		m.NodeLastBootTime,
		m.NodeGroupSize,
		m.NodeGroupNodesReady,
		m.GRPCRequestsTotal,
		m.GRPCRequestDuration,
		m.GRPCRequestErrors,
	)

	// Also register Go runtime metrics
	m.registry.MustRegister(collectors.NewGoCollector())
	m.registry.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	return m
}

// RecordPowerOn records a successful power on operation.
func (m *Metrics) RecordPowerOn(node, group, provider string, duration time.Duration) {
	m.NodePowerOnTotal.WithLabelValues(node, group, provider).Inc()
	m.NodePowerOnDuration.WithLabelValues(node, group).Observe(duration.Seconds())
	m.NodeLastBootTime.WithLabelValues(node, group).SetToCurrentTime()
	m.NodeBootAttempts.WithLabelValues(node, group).Inc()
}

// RecordPowerOnError records a power on error.
func (m *Metrics) RecordPowerOnError(node, group, provider, errorType string) {
	m.NodePowerOnErrors.WithLabelValues(node, group, provider, errorType).Inc()
}

// RecordPowerOff records a successful power off operation.
func (m *Metrics) RecordPowerOff(node, group, provider string) {
	m.NodePowerOffTotal.WithLabelValues(node, group, provider).Inc()
}

// RecordPowerOffError records a power off error.
func (m *Metrics) RecordPowerOffError(node, group, provider, errorType string) {
	m.NodePowerOffErrors.WithLabelValues(node, group, provider, errorType).Inc()
}

// RecordPoECheck records a PoE status check.
func (m *Metrics) RecordPoECheck(node, provider string, enabled bool) {
	m.PoECheckTotal.WithLabelValues(node, provider).Inc()
	m.PoELastCheckTime.WithLabelValues(node, provider).SetToCurrentTime()
	status := 0.0
	if enabled {
		status = 1.0
	}
	m.PoEPortStatus.WithLabelValues(node, "0", provider).Set(status)
}

// RecordPoECheckError records a PoE check error.
func (m *Metrics) RecordPoECheckError(node, provider, errorType string) {
	m.PoECheckErrors.WithLabelValues(node, provider, errorType).Inc()
}

// RecordPoEMismatch records a PoE state mismatch.
func (m *Metrics) RecordPoEMismatch(node, provider string, expected, actual bool) {
	expectedStr := "disabled"
	if expected {
		expectedStr = "enabled"
	}
	actualStr := "disabled"
	if actual {
		actualStr = "enabled"
	}
	m.PoEStateMismatches.WithLabelValues(node, provider, expectedStr, actualStr).Inc()
}

// RecordBootSuccess records a successful node boot.
func (m *Metrics) RecordBootSuccess(node, group string) {
	m.NodeBootSuccesses.WithLabelValues(node, group).Inc()
}

// RecordBootFailure records a failed node boot.
func (m *Metrics) RecordBootFailure(node, group string) {
	m.NodeBootFailures.WithLabelValues(node, group).Inc()
}

// RecordBootRetry records a boot retry attempt.
func (m *Metrics) RecordBootRetry(node, group string) {
	m.NodeBootRetries.WithLabelValues(node, group).Inc()
}

// UpdateNodeGroupSize updates the node group size metric.
func (m *Metrics) UpdateNodeGroupSize(group string, size int) {
	m.NodeGroupSize.WithLabelValues(group).Set(float64(size))
}

// UpdateNodeGroupReady updates the ready nodes count for a group.
func (m *Metrics) UpdateNodeGroupReady(group string, ready int) {
	m.NodeGroupNodesReady.WithLabelValues(group).Set(float64(ready))
}

// RecordGRPCRequest records a gRPC request.
func (m *Metrics) RecordGRPCRequest(method string, duration time.Duration) {
	m.GRPCRequestsTotal.WithLabelValues(method).Inc()
	m.GRPCRequestDuration.WithLabelValues(method).Observe(duration.Seconds())
}

// RecordGRPCError records a gRPC error.
func (m *Metrics) RecordGRPCError(method, errorType string) {
	m.GRPCRequestErrors.WithLabelValues(method, errorType).Inc()
}

// Handler returns the HTTP handler for the metrics endpoint.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	})
}

// Start starts the metrics HTTP server.
func (m *Metrics) Start(cfg config.MetricsConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.server != nil {
		return fmt.Errorf("metrics server already running")
	}

	mux := http.NewServeMux()
	mux.Handle(cfg.Path, m.Handler())
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	m.server = &http.Server{
		Addr:    fmt.Sprintf(":%d", cfg.Port),
		Handler: mux,
	}

	go func() {
		log.Info().Int("port", cfg.Port).Str("path", cfg.Path).Msg("starting metrics server")
		if err := m.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error().Err(err).Msg("metrics server error")
		}
	}()

	return nil
}

// Stop stops the metrics HTTP server.
func (m *Metrics) Stop(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.server == nil {
		return nil
	}

	err := m.server.Shutdown(ctx)
	m.server = nil
	return err
}
