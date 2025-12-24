// Package app provides the main application orchestration.
package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/config"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/drainer"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/k8s"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodemanager"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/observability"
	pb "github.com/tuxig/cluster-autoscaler-metal-provider/internal/protos"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/server"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/store"
)

// CLIOverrides contains command-line flag overrides for backwards compatibility.
type CLIOverrides struct {
	Port              int
	Debug             bool
	Kubeconfig        string
	DrainNodes        bool
	ForceRemove       bool
	PoECheckInterval  time.Duration
	BootTimeout       time.Duration
	BootMaxRetries    int
	BootRetryInterval time.Duration
	LeaderElection    bool
	LeaseName         string
	LeaseNamespace    string
	LeaseDuration     time.Duration
	RenewDeadline     time.Duration
	RetryPeriod       time.Duration
	MetricsPort       int
}

// App is the main application that orchestrates all components.
type App struct {
	cfg           config.AppConfig
	configManager *config.Manager

	// Core components
	registry   *nodemanager.Registry
	nodeStore  *store.NodeStore
	grpcServer *grpc.Server

	// Optional components
	poeChecker    *nodemanager.PoEStateChecker
	k8sClient     kubernetes.Interface
	leaderElector *k8s.LeaderElector
	leaderCancel  context.CancelFunc

	// Observability
	metrics *observability.Metrics
	tracer  *observability.Tracer
}

// New creates a new application instance.
func New(configPath string) (*App, error) {
	return NewWithOverrides(configPath, CLIOverrides{})
}

// NewWithOverrides creates a new application instance with CLI overrides.
func NewWithOverrides(configPath string, overrides CLIOverrides) (*App, error) {
	// Load configuration
	configManager, err := config.NewManager(configPath)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}

	// Apply environment overrides
	configManager.ApplyEnvironmentOverrides()

	// Apply CLI overrides
	applyCLIOverrides(configManager, overrides)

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

	// Initialize Kubernetes client (optional)
	if err := app.initKubernetes(); err != nil {
		log.Warn().Err(err).Msg("kubernetes client not available, some features disabled")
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
	// Create power API wrapper
	powerAPI := a.createPowerAPI()

	// Create drainer if enabled
	var drainerAPI drainer.DrainerAPI = &drainer.NoOpDrainer{}
	var nodeLister drainer.NodeListerAPI = &drainer.NoOpNodeLister{}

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
		nodeLister = drainer.NewNodeLister(a.k8sClient)
	}

	// Initialize node store with power API and drainer
	a.nodeStore = store.NewNodeStoreWithDrainerAndLister(powerAPI, drainerAPI, nodeLister)

	// Load providers and devices from config
	loader := NewLoader(a.registry, a.nodeStore, a.metrics)
	if err := loader.Load(a.cfg); err != nil {
		return fmt.Errorf("load node config: %w", err)
	}

	// Initialize PoE checker if enabled
	if a.cfg.NodeManager.PoEChecker.Enabled {
		opts := nodemanager.PoEStateCheckerOptions{
			Interval:      a.cfg.NodeManager.PoEChecker.Interval,
			BootTimeout:   a.cfg.NodeManager.BootRetry.Timeout,
			MaxRetries:    a.cfg.NodeManager.BootRetry.MaxRetries,
			RetryInterval: a.cfg.NodeManager.BootRetry.RetryInterval,
		}

		var nodeListerAPI nodemanager.NodeListerAPI
		if a.k8sClient != nil {
			nodeListerAPI = &k8sNodeLister{client: a.k8sClient}
		}

		a.poeChecker = nodemanager.NewPoEStateCheckerWithOptions(a.registry, nodeListerAPI, opts)
	}
	return nil
}

func (a *App) onConfigReload(cfg config.AppConfig) error {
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

	// Start PoE checker
	if a.poeChecker != nil {
		a.poeChecker.Start(ctx)
		log.Info().
			Dur("interval", a.cfg.NodeManager.PoEChecker.Interval).
			Msg("PoE state checker started")
	}

	// Setup gRPC server
	serverCfg := a.toServerConfig()
	grpcService := server.NewCloudProviderServer(serverCfg, a.nodeStore)

	// Add metrics interceptor if enabled
	var serverOpts []grpc.ServerOption
	if a.metrics != nil {
		serverOpts = append(serverOpts, grpc.UnaryInterceptor(a.metricsInterceptor))
	}
	a.grpcServer = grpc.NewServer(serverOpts...)
	pb.RegisterCloudProviderServer(a.grpcServer, grpcService)

	// Start gRPC server
	lis, err := net.Listen("tcp", fmt.Sprintf(":%d", a.cfg.Server.Port))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	// Handle leader election if enabled
	if a.cfg.Kubernetes.LeaderElection.Enabled && a.k8sClient != nil {
		if err := a.startWithLeaderElection(ctx, lis); err != nil {
			return err
		}
	} else {
		go a.serveGRPC(lis)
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

func (a *App) serveGRPC(lis net.Listener) {
	if err := a.grpcServer.Serve(lis); err != nil {
		log.Error().Err(err).Msg("gRPC server error")
	}
}

func (a *App) startWithLeaderElection(ctx context.Context, lis net.Listener) error {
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
		log.Info().Msg("started leading, starting gRPC server")
		go a.serveGRPC(lis)
		if a.poeChecker != nil {
			a.poeChecker.Start(ctx)
		}
	})

	a.leaderElector.OnStoppedLeading(func() {
		log.Info().Msg("stopped leading")
		a.grpcServer.GracefulStop()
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

	// Stop leader election
	if a.leaderCancel != nil {
		a.leaderCancel()
	}

	// Stop leader elector
	if a.leaderElector != nil {
		a.leaderElector.Stop()
	}

	// Stop gRPC server
	if a.grpcServer != nil {
		a.grpcServer.GracefulStop()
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
	providers := a.cfg.Devices
	if len(providers) == 0 {
		providers = a.cfg.Providers
	}

	devices := make([]server.ProviderConfig, 0, len(providers))
	for _, p := range providers {
		devMap := make(map[int]server.DeviceConfig)
		for port, dev := range p.Devices {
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

// applyCLIOverrides applies command-line flag overrides to the configuration.
func applyCLIOverrides(m *config.Manager, o CLIOverrides) {
	cfg := m.Config()

	// Server overrides
	if o.Port > 0 {
		cfg.Server.Port = o.Port
	}
	if o.Debug {
		cfg.Server.Debug = true
	}

	// Kubernetes overrides
	if o.Kubeconfig != "" {
		cfg.Kubernetes.Kubeconfig = o.Kubeconfig
	}
	cfg.Kubernetes.DrainNodes = o.DrainNodes
	cfg.Kubernetes.ForceRemove = o.ForceRemove

	// Leader election overrides
	if o.LeaderElection {
		cfg.Kubernetes.LeaderElection.Enabled = true
	}
	if o.LeaseName != "" {
		cfg.Kubernetes.LeaderElection.LeaseName = o.LeaseName
	}
	if o.LeaseNamespace != "" {
		cfg.Kubernetes.LeaderElection.LeaseNamespace = o.LeaseNamespace
	}
	if o.LeaseDuration > 0 {
		cfg.Kubernetes.LeaderElection.LeaseDuration = o.LeaseDuration
	}
	if o.RenewDeadline > 0 {
		cfg.Kubernetes.LeaderElection.RenewDeadline = o.RenewDeadline
	}
	if o.RetryPeriod > 0 {
		cfg.Kubernetes.LeaderElection.RetryPeriod = o.RetryPeriod
	}

	// NodeManager overrides
	if o.PoECheckInterval > 0 {
		cfg.NodeManager.PoEChecker.Enabled = true
		cfg.NodeManager.PoEChecker.Interval = o.PoECheckInterval
	}
	if o.BootTimeout > 0 {
		cfg.NodeManager.BootRetry.Timeout = o.BootTimeout
	}
	if o.BootMaxRetries > 0 {
		cfg.NodeManager.BootRetry.MaxRetries = o.BootMaxRetries
	}
	if o.BootRetryInterval > 0 {
		cfg.NodeManager.BootRetry.RetryInterval = o.BootRetryInterval
	}

	// Metrics overrides
	if o.MetricsPort > 0 {
		cfg.Observability.Metrics.Port = o.MetricsPort
	}

	m.SetConfig(cfg)
}
