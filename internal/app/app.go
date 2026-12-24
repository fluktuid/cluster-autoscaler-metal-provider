// Package app provides the main application orchestration.
package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	grpc_health_v1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/config"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/k8s"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/multicluster"
	drainer "github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodeCleaner"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodemanager"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/observability"
	pb "github.com/tuxig/cluster-autoscaler-metal-provider/internal/protos"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/server"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/store"
)

// App is the main application that orchestrates all components.
type App struct {
	cfg           config.AppConfig
	configManager *config.Manager

	// Core components
	registry     *nodemanager.Registry
	nodeStore    *store.NodeStore
	grpcServer   *grpc.Server
	grpcServerMu sync.RWMutex

	// Multi-cluster support
	multiClusterMgr *multicluster.Manager

	// Optional components
	poeChecker     *nodemanager.PoEStateChecker
	fallback       *store.FallbackController
	fallbackMu     sync.RWMutex
	fallbackLeader context.Context
	k8sClient      kubernetes.Interface
	leaderElector  *k8s.LeaderElector
	leaderCancel   context.CancelFunc

	// Observability
	metrics *observability.Metrics
	tracer  *observability.Tracer
}

// New creates a new application instance.
func New(configPath string) (*App, error) {
	return NewWithOverrides(configPath)
}

// NewWithOverrides creates a new application instance with CLI overrides.
func NewWithOverrides(configPath string) (*App, error) {
	// Load configuration
	configManager, err := config.NewManager(configPath)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}

	// Apply environment overrides
	configManager.ApplyEnvironmentOverrides()

	cfg := configManager.Config()

	app := &App{
		cfg:           cfg,
		configManager: configManager,
	}

	// Setup logging
	app.setupLogging()

	// Initialize core components
	if err := app.initCore(); err != nil {
		return nil, fmt.Errorf("init core: %w", err)
	}

	// Initialize observability
	if err := app.initObservability(); err != nil {
		return nil, fmt.Errorf("init observability: %w", err)
	}

	// Initialize Kubernetes client (optional, single-cluster mode only)
	if !cfg.IsMultiCluster() {
		if err := app.initKubernetes(); err != nil {
			log.Warn().Err(err).Msg("kubernetes client not available, some features disabled")
		}
	}

	// Initialize node manager components
	if err := app.initNodeManager(); err != nil {
		return nil, fmt.Errorf("init node manager: %w", err)
	}

	// Setup config reload handler
	configManager.OnReload(app.onConfigReload)

	return app, nil
}

func (a *App) setupLogging() {
	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix
	if a.cfg.Server.Debug {
		zerolog.SetGlobalLevel(zerolog.DebugLevel)
	} else {
		zerolog.SetGlobalLevel(zerolog.InfoLevel)
	}
	log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr})
}

func (a *App) initCore() error {
	// Initialize registry
	a.registry = nodemanager.NewRegistry()

	return nil
}

func (a *App) initObservability() error {
	// Initialize metrics
	if a.cfg.Observability.Metrics.Enabled {
		a.metrics = observability.NewMetrics()
	}

	// Initialize tracing
	if a.cfg.Observability.Tracing.Enabled {
		tracer, err := observability.NewTracer(a.cfg.Observability.Tracing)
		if err != nil {
			return fmt.Errorf("init tracer: %w", err)
		}
		a.tracer = tracer
	}
	return nil
}

func (a *App) initKubernetes() error {
	var restConfig *rest.Config
	var err error

	if a.cfg.Kubernetes.Kubeconfig != "" {
		restConfig, err = clientcmd.BuildConfigFromFlags("", a.cfg.Kubernetes.Kubeconfig)
	} else {
		restConfig, err = rest.InClusterConfig()
	}
	if err != nil {
		return err
	}

	a.k8sClient, err = kubernetes.NewForConfig(restConfig)
	if err != nil {
		return err
	}

	return nil
}

func (a *App) initNodeManager() error {
	if a.cfg.NodeManager.Fallback.Enabled {
		if a.cfg.IsMultiCluster() {
			return fmt.Errorf("boot fallback is not supported in multi-cluster mode")
		}
		if a.k8sClient == nil || !a.cfg.Kubernetes.LeaderElection.Enabled || !a.cfg.Kubernetes.DrainNodes {
			return fmt.Errorf("boot fallback requires Kubernetes access, leader election and node draining")
		}
	}
	// Create power API wrapper.
	powerAPI := a.createPowerAPI()

	// Multi-cluster mode
	if a.cfg.IsMultiCluster() {
		return a.initMultiCluster(powerAPI)
	}

	// Single-cluster mode (backwards compatible)
	return a.initSingleCluster(powerAPI)
}

func (a *App) initMultiCluster(basePowerAPI nodemanager.PowerAPI) error {
	log.Info().Int("clusters", len(a.cfg.Clusters)).Msg("initializing multi-cluster mode")

	// Load shared providers first
	loader := NewLoader(a.registry, nil, a.metrics)
	if err := loader.LoadProviders(a.cfg); err != nil {
		return fmt.Errorf("load shared providers: %w", err)
	}

	mgr := multicluster.NewManager(a.registry, a.metrics)
	if err := mgr.Initialize(a.cfg, basePowerAPI); err != nil {
		return fmt.Errorf("initialize multi-cluster manager: %w", err)
	}

	a.multiClusterMgr = mgr
	return nil
}

func (a *App) initSingleCluster(powerAPI nodemanager.PowerAPI) error {
	// Create drainer if enabled - default to NoOp implementations
	var drainerAPI drainer.NodeCleanerAPI = &drainer.NoOpNodeCleaner{}
	var nodeLister drainer.NodeListerAPI = &drainer.NoOpNodeLister{}

	log.Info().Bool("drainNodes", a.cfg.Kubernetes.DrainNodes).Bool("hasK8sClient", a.k8sClient != nil).Msg("initializing node manager")

	if a.k8sClient != nil {
		nodeLister = drainer.NewNodeLister(a.k8sClient)
	}
	if a.cfg.Kubernetes.DrainNodes && a.k8sClient != nil {
		drainerCfg := drainer.Config{
			GracePeriodSeconds: 30,
			Timeout:            5 * time.Minute,
			IgnoreDaemonSets:   true,
			DeleteEmptyDirData: true,
			Force:              a.cfg.Kubernetes.ForceRemove,
		}
		d := drainer.New(a.k8sClient, drainerCfg)
		drainerAPI = d
		log.Info().Msg("using real Drainer for node drain and removal")
	} else {
		log.Warn().Msg("nodes will NOT be drained or removed from cluster")
	}

	// Initialize node store with power API and drainer
	a.nodeStore = store.NewNodeStoreWithNodeCleanerAndLister(powerAPI, drainerAPI, nodeLister)

	// Load providers and devices from config
	loader := NewLoader(a.registry, a.nodeStore, a.metrics)
	if err := loader.Load(a.cfg); err != nil {
		return fmt.Errorf("load node config: %w", err)
	}

	if a.cfg.NodeManager.Fallback.Enabled {
		var err error
		a.fallback, err = store.NewFallbackController(a.nodeStore, a.registry, a.k8sClient, a.cfg.NodeManager.Fallback)
		if err != nil {
			return fmt.Errorf("configure boot fallback: %w", err)
		}
	} else if a.cfg.NodeManager.PoEChecker.Enabled {
		opts := nodemanager.PoEStateCheckerOptions{
			Interval:      a.cfg.NodeManager.PoEChecker.Interval,
			BootTimeout:   a.cfg.NodeManager.BootRetry.Timeout,
			MaxRetries:    a.cfg.NodeManager.BootRetry.MaxRetries,
			RetryInterval: a.cfg.NodeManager.BootRetry.RetryInterval,
		}
		var lister nodemanager.NodeListerAPI
		if a.k8sClient != nil {
			lister = &k8sNodeLister{client: a.k8sClient}
		}
		a.poeChecker = nodemanager.NewPoEStateCheckerWithOptions(a.registry, lister, opts)
	}
	return nil
}

func (a *App) onConfigReload(cfg config.AppConfig) error {
	if a.fallback != nil || cfg.NodeManager.Fallback.Enabled {
		return fmt.Errorf("fallback configuration changes require a provider restart")
	}
	a.cfg = cfg

	// Reload providers and devices
	loader := NewLoader(a.registry, a.nodeStore, a.metrics)
	return loader.Reload(cfg)
}

// Run starts all components and blocks until shutdown.
func (a *App) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Start metrics server
	if a.metrics != nil {
		if err := a.metrics.Start(a.cfg.Observability.Metrics); err != nil {
			return fmt.Errorf("start metrics: %w", err)
		}
		log.Info().
			Int("port", a.cfg.Observability.Metrics.Port).
			Str("path", a.cfg.Observability.Metrics.Path).
			Msg("metrics server started")
	}

	// Start config watcher
	if err := a.configManager.Start(); err != nil {
		log.Warn().Err(err).Msg("config watcher not started")
	}

	// Multi-cluster mode
	if a.multiClusterMgr != nil {
		return a.runMultiCluster(ctx)
	}

	// Single-cluster mode
	return a.runSingleCluster(ctx)
}

func (a *App) runMultiCluster(ctx context.Context) error {
	// Sync state with all clusters
	a.multiClusterMgr.SyncWithClusters(ctx)

	// Start all cluster gRPC servers
	if err := a.multiClusterMgr.Start(); err != nil {
		return fmt.Errorf("start multi-cluster servers: %w", err)
	}

	for name, cluster := range a.multiClusterMgr.Clusters() {
		log.Info().Str("cluster", name).Int("port", cluster.Port).Msg("cluster gRPC server started")
	}

	// Wait for shutdown signal
	return a.waitForShutdown(ctx)
}

func (a *App) runSingleCluster(ctx context.Context) error {
	if a.k8sClient != nil {
		if err := a.nodeStore.SyncWithCluster(ctx); err != nil {
			return fmt.Errorf("sync node groups before serving: %w", err)
		}
	}

	// Start PoE checker
	if a.poeChecker != nil && !a.cfg.Kubernetes.LeaderElection.Enabled {
		a.poeChecker.Start(ctx)
		log.Info().
			Dur("interval", a.cfg.NodeManager.PoEChecker.Interval).
			Msg("PoE state checker started")
	}

	// Create the listener once. A fresh gRPC server is created for each
	// leadership term; grpc.Server cannot be reused after Stop/GracefulStop.
	serverCfg := a.toServerConfig()
	grpcService := server.NewCloudProviderServer(serverCfg, a.nodeStore)

	// Start gRPC server
	lis, err := net.Listen("tcp", fmt.Sprintf(":%d", a.cfg.Server.Port))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	// Handle leader election if enabled
	if a.cfg.Kubernetes.LeaderElection.Enabled && a.k8sClient != nil {
		if err := a.startWithLeaderElection(ctx, lis, grpcService); err != nil {
			return err
		}
	} else {
		a.startGRPC(lis, grpcService)
	}

	log.Info().Int("port", a.cfg.Server.Port).Msg("gRPC server started")

	// Wait for shutdown signal
	return a.waitForShutdown(ctx)
}

func (a *App) createPowerAPI() nodemanager.PowerAPI {
	var powerAPI nodemanager.PowerAPI = a.registry

	// Wrap with tracked registry if PoE checker is enabled
	if a.poeChecker != nil {
		powerAPI = nodemanager.NewTrackedRegistry(a.registry, a.poeChecker)
	}

	// Wrap with metrics if enabled
	if a.metrics != nil {
		powerAPI = &metricsWrappedPowerAPI{
			inner:    powerAPI,
			metrics:  a.metrics,
			registry: a.registry,
		}
	}

	return powerAPI
}

func (a *App) newGRPCServer(grpcService *server.CloudProviderServer, serving bool) (*grpc.Server, *health.Server) {
	var serverOpts []grpc.ServerOption
	var interceptors []grpc.UnaryServerInterceptor
	if a.fallback != nil {
		interceptors = append(interceptors, a.fallbackLeaderInterceptor)
	}
	if a.metrics != nil {
		interceptors = append(interceptors, a.metricsInterceptor)
	}
	if len(interceptors) != 0 {
		serverOpts = append(serverOpts, grpc.ChainUnaryInterceptor(interceptors...))
	}
	grpcServer := grpc.NewServer(serverOpts...)
	pb.RegisterCloudProviderServer(grpcServer, grpcService)
	healthServer := health.NewServer()
	status := grpc_health_v1.HealthCheckResponse_NOT_SERVING
	if serving {
		status = grpc_health_v1.HealthCheckResponse_SERVING
	}
	healthServer.SetServingStatus("", status)
	grpc_health_v1.RegisterHealthServer(grpcServer, healthServer)
	return grpcServer, healthServer
}

func (a *App) startGRPC(lis net.Listener, grpcService *server.CloudProviderServer) {
	grpcServer, _ := a.newGRPCServer(grpcService, true)
	a.grpcServerMu.Lock()
	a.grpcServer = grpcServer
	a.grpcServerMu.Unlock()
	go func() {
		if err := grpcServer.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			log.Error().Err(err).Msg("gRPC server error")
		}
	}()
}

func (a *App) startWithLeaderElection(ctx context.Context, lis net.Listener, grpcService *server.CloudProviderServer) error {
	leCfg := a.cfg.Kubernetes.LeaderElection

	leaderConfig := k8s.LeaderElectionConfig{
		LeaseName:      leCfg.LeaseName,
		LeaseNamespace: leCfg.LeaseNamespace,
		LeaseDuration:  leCfg.LeaseDuration,
		RenewDeadline:  leCfg.RenewDeadline,
		RetryPeriod:    leCfg.RetryPeriod,
		Address:        fmt.Sprintf(":%d", a.cfg.Server.Port),
	}

	leaderCtx, leaderCancel := context.WithCancel(ctx)
	a.leaderCancel = leaderCancel

	a.leaderElector = k8s.NewLeaderElector(a.k8sClient, leaderConfig)

	a.leaderElector.OnStartedLeading(func(ctx context.Context) {
		if a.fallback != nil {
			if err := a.fallback.Initialize(ctx); err != nil {
				log.Error().Err(err).Msg("cannot load fallback state; relinquishing leadership")
				leaderCancel()
				return
			}
			if err := a.nodeStore.SyncWithCluster(ctx); err != nil {
				log.Error().Err(err).Msg("cannot reconcile fallback state; relinquishing leadership")
				leaderCancel()
				return
			}
			a.fallbackMu.Lock()
			a.fallbackLeader = ctx
			a.fallbackMu.Unlock()
			go a.fallback.Run(ctx)
		}
		log.Info().Msg("started leading, starting gRPC server")
		grpcServer, _ := a.newGRPCServer(grpcService, true)
		a.grpcServerMu.Lock()
		a.grpcServer = grpcServer
		a.grpcServerMu.Unlock()
		go func() {
			if err := grpcServer.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
				log.Error().Err(err).Msg("gRPC server error")
			}
		}()
		if a.poeChecker != nil {
			a.poeChecker.Start(ctx)
		}
	})

	a.leaderElector.OnStoppedLeading(func() {
		log.Info().Msg("stopped leading")
		a.fallbackMu.Lock()
		a.fallbackLeader = nil
		a.fallbackMu.Unlock()
		a.grpcServerMu.Lock()
		grpcServer := a.grpcServer
		a.grpcServer = nil
		a.grpcServerMu.Unlock()
		if grpcServer != nil {
			// Stop immediately so in-flight autoscaler RPCs receive an unavailable
			// response instead of waiting through a stale leadership term.
			grpcServer.Stop()
		}
		if a.poeChecker != nil {
			a.poeChecker.Stop()
		}
	})

	a.leaderElector.OnNewLeader(func(identity string) {
		log.Info().Str("leader", identity).Msg("new leader elected")
	})

	go func() {
		if err := a.leaderElector.Start(leaderCtx); err != nil {
			log.Error().Err(err).Msg("leader election error")
		}
	}()

	return nil
}

func (a *App) waitForShutdown(ctx context.Context) error {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		log.Info().Str("signal", sig.String()).Msg("received shutdown signal")
	case <-ctx.Done():
		log.Info().Msg("context cancelled")
	}

	return a.Shutdown()
}

// Shutdown gracefully shuts down all components.
func (a *App) Shutdown() error {
	log.Info().Msg("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Stop multi-cluster manager
	if a.multiClusterMgr != nil {
		a.multiClusterMgr.Stop()
	}

	// Stop leader election
	if a.leaderCancel != nil {
		a.leaderCancel()
	}

	// Stop leader elector
	if a.leaderElector != nil {
		a.leaderElector.Stop()
	}

	// Stop gRPC server
	a.grpcServerMu.Lock()
	grpcServer := a.grpcServer
	a.grpcServer = nil
	a.grpcServerMu.Unlock()
	if grpcServer != nil {
		grpcServer.GracefulStop()
	}

	// Stop PoE checker
	if a.poeChecker != nil {
		a.poeChecker.Stop()
	}

	// Stop config watcher
	a.configManager.Stop()

	// Stop metrics
	if a.metrics != nil {
		if err := a.metrics.Stop(shutdownCtx); err != nil {
			log.Warn().Err(err).Msg("metrics shutdown error")
		}
	}

	// Stop tracer
	if a.tracer != nil {
		if err := a.tracer.Shutdown(shutdownCtx); err != nil {
			log.Warn().Err(err).Msg("tracer shutdown error")
		}
	}

	log.Info().Msg("shutdown complete")
	return nil
}

// fallbackLeaderInterceptor cancels in-flight RPCs when leadership is lost.
func (a *App) fallbackLeaderInterceptor(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
	a.fallbackMu.RLock()
	leader := a.fallbackLeader
	a.fallbackMu.RUnlock()
	if leader == nil || leader.Err() != nil {
		return nil, status.Error(codes.Unavailable, "fallback leader unavailable")
	}
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(leader, cancel)
	defer stop()
	return handler(requestCtx, req)
}

func (a *App) metricsInterceptor(
	ctx context.Context,
	req interface{},
	info *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (interface{}, error) {
	start := time.Now()
	resp, err := handler(ctx, req)
	duration := time.Since(start)

	a.metrics.RecordGRPCRequest(info.FullMethod, duration)
	if err != nil {
		a.metrics.RecordGRPCError(info.FullMethod, "error")
	}

	return resp, err
}

// k8sNodeLister implements nodemanager.NodeListerAPI using Kubernetes API.
type k8sNodeLister struct {
	client kubernetes.Interface
}

func (c *k8sNodeLister) ListNodes(ctx context.Context) ([]string, error) {
	nodes, err := c.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(nodes.Items))
	for _, node := range nodes.Items {
		names = append(names, node.Name)
	}
	return names, nil
}

func (c *k8sNodeLister) ListReadyNodes(ctx context.Context) ([]string, error) {
	nodes, err := c.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(nodes.Items))
	for _, node := range nodes.Items {
		for _, cond := range node.Status.Conditions {
			if cond.Type == "Ready" && cond.Status == "True" {
				names = append(names, node.Name)
				break
			}
		}
	}
	return names, nil
}

// metricsWrappedPowerAPI wraps PowerAPI with metrics recording.
type metricsWrappedPowerAPI struct {
	inner    nodemanager.PowerAPI
	metrics  *observability.Metrics
	registry *nodemanager.Registry
}

func (m *metricsWrappedPowerAPI) PowerOn(ctx context.Context, deviceName string) error {
	start := time.Now()
	err := m.inner.PowerOn(ctx, deviceName)
	duration := time.Since(start)

	device, provider, _ := m.registry.DeviceMapping(deviceName)
	group := device.Group
	if group == "" {
		group = "default"
	}

	if err != nil {
		m.metrics.RecordPowerOnError(deviceName, group, provider, "power_on_failed")
	} else {
		m.metrics.RecordPowerOn(deviceName, group, provider, duration)
	}
	return err
}

func (m *metricsWrappedPowerAPI) PowerOff(ctx context.Context, deviceName string) error {
	err := m.inner.PowerOff(ctx, deviceName)

	device, provider, _ := m.registry.DeviceMapping(deviceName)
	group := device.Group
	if group == "" {
		group = "default"
	}

	if err != nil {
		m.metrics.RecordPowerOffError(deviceName, group, provider, "power_off_failed")
	} else {
		m.metrics.RecordPowerOff(deviceName, group, provider)
	}
	return err
}

// toServerConfig converts AppConfig to server.Config.
func (a *App) toServerConfig() server.Config {
	nodeGroups := make(map[string]server.NodeGroupConfig)
	for name, ng := range a.cfg.NodeGroups {
		devices := make([]server.WOLDeviceConfig, 0, len(ng.Devices))
		for _, d := range ng.Devices {
			devices = append(devices, server.WOLDeviceConfig{
				Name: d.Name,
				MAC:  d.MAC,
			})
		}

		instances := make(map[string]server.NodeTemplateConfig)
		for instName, inst := range ng.Instances {
			instances[instName] = server.NodeTemplateConfig{
				Labels:          inst.Labels,
				Capacity:        convertResourceConfig(inst.Capacity),
				Allocatable:     convertResourceConfig(inst.Allocatable),
				Architecture:    inst.Architecture,
				OperatingSystem: inst.OperatingSystem,
			}
		}

		nodeGroups[name] = server.NodeGroupConfig{
			MinSize:          ng.MinSize,
			MaxSize:          ng.MaxSize,
			Devices:          devices,
			BroadcastAddress: ng.BroadcastAddress,
			Template: server.NodeTemplateConfig{
				Labels:          ng.Template.Labels,
				Capacity:        convertResourceConfig(ng.Template.Capacity),
				Allocatable:     convertResourceConfig(ng.Template.Allocatable),
				Architecture:    ng.Template.Architecture,
				OperatingSystem: ng.Template.OperatingSystem,
			},
			Instances: instances,
		}
	}

	// Use Providers if Devices is empty (backwards compatibility)
	providers := a.cfg.Providers

	devices := make([]server.ProviderConfig, 0, len(providers))
	for _, p := range providers {
		devMap := make(map[int]server.DeviceConfig)
		for portStr, dev := range p.Devices {
			port, err := strconv.Atoi(portStr)
			if err != nil {
				log.Warn().Err(err).Str("port", portStr).Msg("invalid port number in config, skipping device")
				continue
			}
			devMap[port] = server.DeviceConfig{
				Name:  dev.Name,
				MAC:   dev.MAC,
				Group: dev.Group,
			}
		}
		devices = append(devices, server.ProviderConfig{
			Name: p.Name,
			IP:   p.IP,
			Type: p.Type,
			Credentials: server.CredentialsConfig{
				Username: p.Credentials.Username,
				Password: p.Credentials.Password,
			},
			Devices: devMap,
		})
	}

	return server.Config{
		NodeGroups: nodeGroups,
		Devices:    devices,
	}
}

func convertResourceConfig(r config.ResourceConfig) server.ResourceConfig {
	return server.ResourceConfig{
		CPU:              r.CPU,
		Memory:           r.Memory,
		Pods:             r.Pods,
		EphemeralStorage: r.EphemeralStorage,
	}
}
