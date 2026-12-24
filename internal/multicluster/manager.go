package multicluster

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/bootstrap"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/config"
	nodeCleaner "github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodeCleaner"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodemanager"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/observability"
	pb "github.com/tuxig/cluster-autoscaler-metal-provider/internal/protos"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/server"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/store"
)

// ClusterInstance holds all components for a single cluster.
type ClusterInstance struct {
	Name       string
	Priority   int
	Port       int
	Config     config.ClusterConfig
	K8sClient  kubernetes.Interface
	NodeStore  *store.NodeStore
	GRPCServer *grpc.Server
	Listener   net.Listener
}

// Manager coordinates multiple cluster instances sharing a node pool.
type Manager struct {
	pool            *NodePool
	clusters        map[string]*ClusterInstance
	registry        *nodemanager.Registry
	metrics         *observability.Metrics
	lifecycleRouter *bootstrap.Router
	workloadScorer  *K8sWorkloadScorer
}

// NewManager creates a new multi-cluster manager.
func NewManager(registry *nodemanager.Registry, metrics *observability.Metrics) *Manager {
	return &Manager{
		pool:            NewNodePool(),
		clusters:        make(map[string]*ClusterInstance),
		registry:        registry,
		metrics:         metrics,
		lifecycleRouter: bootstrap.NewRouter(&bootstrap.NoOp{}),
	}
}

// Pool returns the shared node pool.
func (m *Manager) Pool() *NodePool {
	return m.pool
}

// Clusters returns all cluster instances.
func (m *Manager) Clusters() map[string]*ClusterInstance {
	return m.clusters
}

// Initialize sets up all cluster instances from configuration.
func (m *Manager) Initialize(cfg config.AppConfig, basePowerAPI nodemanager.PowerAPI) error {
	// Enable workload scoring
	m.workloadScorer = NewK8sWorkloadScorer(30 * time.Second)
	m.pool.SetWorkloadScorer(m.workloadScorer)

	for _, clusterCfg := range cfg.Clusters {
		if err := m.initCluster(clusterCfg, cfg, basePowerAPI); err != nil {
			return fmt.Errorf("init cluster %s: %w", clusterCfg.Name, err)
		}
	}

	return nil
}

func (m *Manager) initCluster(clusterCfg config.ClusterConfig, appCfg config.AppConfig, basePowerAPI nodemanager.PowerAPI) error {
	clusterName := clusterCfg.Name

	// Register cluster priority
	m.pool.RegisterCluster(clusterName, clusterCfg.Priority)

	// Register devices for this cluster in the shared pool
	for _, ngCfg := range clusterCfg.NodeGroups {
		for _, dev := range ngCfg.Devices {
			m.pool.RegisterDevice(dev.Name)
		}
	}

	// Create lifecycle manager
	lifecycle := m.createLifecycleManager(clusterCfg)
	m.lifecycleRouter.Register(clusterName, lifecycle)

	// Create cluster-specific PowerAPI
	clusterPower := NewPowerAPI(basePowerAPI, m.pool, m.lifecycleRouter, clusterName)

	// Connect to cluster's Kubernetes API
	k8sClient, err := m.createK8sClient(clusterCfg.Kubernetes)
	if err != nil {
		log.Warn().Err(err).Str("cluster", clusterName).Msg("kubernetes client not available for cluster")
	}

	// Register workload scorer
	if k8sClient != nil {
		m.workloadScorer.RegisterCluster(clusterName, k8sClient)
	}

	// Create drainer
	var drainerAPI nodeCleaner.NodeCleanerAPI = &nodeCleaner.NoOpNodeCleaner{}
	var nodeListerAPI nodeCleaner.NodeListerAPI = &nodeCleaner.NoOpNodeLister{}

	if k8sClient != nil {
		nodeListerAPI = nodeCleaner.NewNodeLister(k8sClient)
	}
	if clusterCfg.Kubernetes.DrainNodes && k8sClient != nil {
		drainerCfg := nodeCleaner.Config{
			GracePeriodSeconds: 30,
			Timeout:            5 * time.Minute,
			IgnoreDaemonSets:   true,
			DeleteEmptyDirData: true,
			Force:              clusterCfg.Kubernetes.ForceRemove,
		}
		drainerAPI = nodeCleaner.New(k8sClient, drainerCfg)
	}

	// Create node store for this cluster
	nodeStore := store.NewNodeStoreWithNodeCleanerAndLister(clusterPower, drainerAPI, nodeListerAPI)

	// Load node groups for this cluster
	m.loadClusterNodeGroups(clusterName, clusterCfg, nodeStore)

	// Build server config for this cluster
	serverCfg := m.buildServerConfig(clusterCfg, appCfg)
	grpcService := server.NewCloudProviderServer(serverCfg, nodeStore)

	// Create gRPC server
	var serverOpts []grpc.ServerOption
	grpcServer := grpc.NewServer(serverOpts...)
	pb.RegisterCloudProviderServer(grpcServer, grpcService)

	// Create listener
	lis, err := net.Listen("tcp", fmt.Sprintf(":%d", clusterCfg.Port))
	if err != nil {
		return fmt.Errorf("listen on port %d: %w", clusterCfg.Port, err)
	}

	m.clusters[clusterName] = &ClusterInstance{
		Name:       clusterName,
		Priority:   clusterCfg.Priority,
		Port:       clusterCfg.Port,
		Config:     clusterCfg,
		K8sClient:  k8sClient,
		NodeStore:  nodeStore,
		GRPCServer: grpcServer,
		Listener:   lis,
	}

	log.Info().
		Str("cluster", clusterName).
		Int("priority", clusterCfg.Priority).
		Int("port", clusterCfg.Port).
		Int("nodeGroups", len(clusterCfg.NodeGroups)).
		Msg("initialized cluster instance")

	return nil
}

func (m *Manager) createLifecycleManager(cfg config.ClusterConfig) bootstrap.NodeLifecycleManager {
	if cfg.Bootstrap.GRPC.Target != "" {
		return bootstrap.NewGRPC(bootstrap.GRPCConfig{
			Target:   cfg.Bootstrap.GRPC.Target,
			Insecure: cfg.Bootstrap.GRPC.Insecure,
			Timeout:  cfg.Bootstrap.GRPC.Timeout,
		})
	}
	if cfg.Bootstrap.Webhook.JoinURL != "" || cfg.Bootstrap.Webhook.ResetURL != "" {
		return bootstrap.NewWebhook(bootstrap.WebhookConfig{
			JoinURL:  cfg.Bootstrap.Webhook.JoinURL,
			ResetURL: cfg.Bootstrap.Webhook.ResetURL,
			Headers:  cfg.Bootstrap.Webhook.Headers,
			Timeout:  cfg.Bootstrap.Webhook.Timeout,
		})
	}
	return &bootstrap.NoOp{}
}

func (m *Manager) createK8sClient(k8sCfg config.KubernetesConfig) (kubernetes.Interface, error) {
	var restConfig *rest.Config
	var err error

	if k8sCfg.Kubeconfig != "" {
		restConfig, err = clientcmd.BuildConfigFromFlags("", k8sCfg.Kubeconfig)
	} else {
		restConfig, err = rest.InClusterConfig()
	}
	if err != nil {
		return nil, err
	}

	return kubernetes.NewForConfig(restConfig)
}

func (m *Manager) loadClusterNodeGroups(clusterName string, clusterCfg config.ClusterConfig, nodeStore *store.NodeStore) {
	for groupName, ngCfg := range clusterCfg.NodeGroups {
		// Prefix group ID with cluster name to ensure uniqueness
		groupID := fmt.Sprintf("%s/%s", clusterName, groupName)

		var devices []string
		for _, dev := range ngCfg.Devices {
			devices = append(devices, dev.Name)
		}

		minSize := ngCfg.MinSize
		maxSize := ngCfg.MaxSize
		if maxSize <= 0 {
			maxSize = len(devices)
		}

		nodeStore.RegisterGroup(groupID, devices, minSize, maxSize)

		log.Info().
			Str("cluster", clusterName).
			Str("group", groupID).
			Int("devices", len(devices)).
			Int("min", minSize).
			Int("max", maxSize).
			Msg("registered cluster node group")
	}
}

func (m *Manager) buildServerConfig(clusterCfg config.ClusterConfig, appCfg config.AppConfig) server.Config {
	nodeGroups := make(map[string]server.NodeGroupConfig)
	for name, ng := range clusterCfg.NodeGroups {
		groupID := fmt.Sprintf("%s/%s", clusterCfg.Name, name)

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

		nodeGroups[groupID] = server.NodeGroupConfig{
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

	return server.Config{
		NodeGroups: nodeGroups,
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

// Start starts all cluster gRPC servers.
func (m *Manager) Start() error {
	for name, cluster := range m.clusters {
		c := cluster // capture for goroutine
		go func(clusterName string) {
			log.Info().Str("cluster", clusterName).Int("port", c.Port).Msg("starting cluster gRPC server")
			if err := c.GRPCServer.Serve(c.Listener); err != nil {
				log.Error().Err(err).Str("cluster", clusterName).Msg("cluster gRPC server error")
			}
		}(name)
	}
	return nil
}

// Stop gracefully stops all cluster gRPC servers.
func (m *Manager) Stop() {
	for name, cluster := range m.clusters {
		log.Info().Str("cluster", name).Msg("stopping cluster gRPC server")
		cluster.GRPCServer.GracefulStop()
	}
}

// SyncWithClusters syncs node state with all cluster Kubernetes APIs.
func (m *Manager) SyncWithClusters(ctx context.Context) {
	for name, cluster := range m.clusters {
		if err := cluster.NodeStore.SyncWithCluster(ctx); err != nil {
			log.Warn().Err(err).Str("cluster", name).Msg("failed to sync nodes with cluster")
		}
	}
}
