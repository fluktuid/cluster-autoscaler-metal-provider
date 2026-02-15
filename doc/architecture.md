# Architecture: Cluster Autoscaler Metal Provider

This document describes the main components and data flows of the metal provider.

## Overview

The project is an **external Cloud Provider** for the Kubernetes Cluster Autoscaler: it scales bare-metal nodes via **Wake-on-LAN (WoL)** or **Switch PoE** (Aruba/HP, Unifi). The autoscaler talks to the provider over gRPC; the provider drives the Registry (devices/providers), NodeStore (node groups, active nodes), and Power API (WoL/PoE).

## Core Components

- **Entry:** `cmd/main.go` → `app.New(configPath)` → `app.Run(ctx)`
- **App** (`internal/app/app.go`): Orchestrates config manager (with reload), Registry, NodeStore, gRPC server, optional K8s client, leader election, PoE checker, metrics, tracer
- **Server** (`internal/server/server.go`): Implements the gRPC CloudProvider API; uses `Store` (NodeStore) and `Config` (node group templates)
- **Store** (`internal/store/store.go`): `NodeStore` with `NodeGroupHandler` per group (devices, active nodes, Power API, NodeCleaner for drain)
- **NodeManager** (`internal/nodemanager/registry.go`): Registry (providers + device mapping), PowerOn/PowerOff via WoL or PoE (Aruba, Unifi)
- **Config** (`internal/config/`): YAML → `AppConfig`; Manager with fsnotify reload
- **Loader** (`internal/app/loader.go`): Loads NodeGroups (WoL) and Providers (PoE) into the registry and registers groups in the NodeStore

## Diagram 1: Component Overview

```mermaid
flowchart TB
  subgraph external [Extern]
    CA[Cluster Autoscaler]
  end

  subgraph provider [Metal Provider]
    GRPC[gRPC Server]
    App[App]
    ConfigMgr[Config Manager]
    Store[NodeStore]
    Registry[Registry]
    Loader[Loader]
    Drainer[Drainer]
    PoEChecker[PoE State Checker]
    Metrics[Metrics]
    Tracer[Tracer]
  end

  subgraph infra [Infrastruktur]
    K8s[Kubernetes API]
    WoL[WoL / Broadcast]
    Aruba[Aruba Switch API]
    Unifi[Unifi Switch API]
  end

  CA -->|gRPC| GRPC
  GRPC --> Store
  App --> ConfigMgr
  App --> Loader
  Loader --> Registry
  Loader --> Store
  Store --> Registry
  Store --> Drainer
  Registry --> WoL
  Registry --> Aruba
  Registry --> Unifi
  PoEChecker --> Registry
  PoEChecker --> K8s
  Drainer --> K8s
  App --> Metrics
  App --> Tracer
```

## Diagram 2: Scale-Up Flow

```mermaid
sequenceDiagram
  participant CA as Cluster Autoscaler
  participant GRPC as CloudProviderServer
  participant Store as NodeStore
  participant Handler as NodeGroupHandler
  participant Power as PowerAPI (Registry)
  participant HW as WoL / PoE Switch

  CA->>GRPC: NodeGroupIncreaseSize(id, delta)
  GRPC->>Store: NodeGroup(id)
  Store-->>GRPC: NodeGroupHandler
  GRPC->>Handler: Increase(ctx, delta)
  loop pro Device
    Handler->>Power: PowerOn(deviceName)
    Power->>HW: Wake / SetPortPoE(port, true)
    HW-->>Power: OK
    Power-->>Handler: nil
    Handler->>Handler: nodes[device] = true
  end
  Handler-->>GRPC: nil
  GRPC-->>CA: NodeGroupIncreaseSizeResponse
```

## Diagram 3: Scale-Down Flow

```mermaid
sequenceDiagram
  participant CA as Cluster Autoscaler
  participant GRPC as CloudProviderServer
  participant Store as NodeStore
  participant Handler as NodeGroupHandler
  participant Cleaner as NodeCleaner
  participant Power as PowerAPI
  participant K8s as Kubernetes API

  CA->>GRPC: NodeGroupDeleteNodes(id, nodes)
  GRPC->>Store: NodeGroup(id)
  GRPC->>Handler: Delete(ctx, nodeNames)
  loop pro Node
    Handler->>Handler: extractDeviceName(node)
    Handler->>Cleaner: DrainAndRemove(ctx, node)
    Cleaner->>K8s: Cordon, Evict, Delete
    K8s-->>Cleaner: OK
    Cleaner-->>Handler: true, nil
    Handler->>Power: PowerOff(device)
    Handler->>Handler: delete(nodes, device)
  end
  Handler-->>GRPC: nil
  GRPC-->>CA: NodeGroupDeleteNodesResponse
```

## Diagram 4: Config Reload and State

```mermaid
flowchart LR
  subgraph input [Eingabe]
    YAML[config.yaml]
  end

  subgraph manager [Config Manager]
    Watch[fsnotify Watch]
    Parse[Parse AppConfig]
    OnReload[OnReload Callback]
  end

  subgraph loader [Loader]
    LoadWOL[loadNodeGroupWOLDevices]
    LoadProviders[loadProviders]
    RegisterGroups[registerNodeGroups]
    UpdateMetrics[updateMetrics]
  end

  subgraph state [Zustand]
    Registry[Registry]
    NodeStore[NodeStore]
  end

  YAML --> Watch
  Watch --> Parse
  Parse --> OnReload
  OnReload --> Loader
  LoadWOL --> Registry
  LoadProviders --> Registry
  RegisterGroups --> NodeStore
  Loader --> UpdateMetrics
```

## Implementation Notes

- **Refresh:** The gRPC `Refresh` method is called by cluster-autoscaler before each main loop. The provider calls `SyncWithCluster` there so `NodeGroupTargetSize` and `NodeGroupNodes` stay in sync with the cluster. An initial sync also runs at startup when a Kubernetes client is available.
- **NodeGroupDecreaseTargetSize:** Cluster-autoscaler uses this RPC as a hint; the actual scale-down is performed via `NodeGroupDeleteNodes` (drain + power off). The provider does not maintain a separate "target size"; `Size()` is the count of active nodes. So `NodeGroupDecreaseTargetSize` is acknowledged and no state change is required; removal is done in `NodeGroupDeleteNodes`.
