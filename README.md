# Cluster Autoscaler Metal Provider

![Build Status](https://img.shields.io/badge/build-passing-brightgreen)

This project implements an external [Cluster Autoscaler](https://github.com/kubernetes/autoscaler) provider for bare-metal nodes.
It enables you to scale up and down your physical physical machines.
This relies on Wake-on-LAN (WoL) or poe-devices with an api (e.g. a switch).

## Use Case

The primary use case is finally getting a scaling for bare-metal based small nodes where a cloud provider API is not available.
So here is the bridge to a scaling metal infrastructure.

Currently supported:
-   **Wake-on-LAN (WoL)**: Sending magic packets to wake up nodes.
-   **Switch Management**: Controlling Power over Ethernet (PoE) or port status on supported switches (e.g., Aruba) to manage node power.

working on (participation wished):
- **BMC-based scaling**: (e.g. idrac) also server can be scaled up and down, so why not do this
- **support more switch manufacturer**: (e.g. unifi switches for small and medium-sized enterprises with small data centers)


## Features

- extend [cluster-autoscaler](https://github.com/kubernetes/autoscaler/tree/master/cluster-autoscaler) to scale bare-metal nodes
- multiple node-groups
- auto-drain nodes on downscaling
- gpu support _(in progress)_

## Installation

### Prerequisites

- A [prepared] Kubernetes cluster.\
  _Nodes must join on boot. At best install them, and join them to your cluster._
- [Helm](https://helm.sh/) installed (optional, for Helm chart installation).

1. deploy [cluster-autoscaler](https://github.com/kubernetes/autoscaler/tree/master/cluster-autoscaler)
```bash
# configmap containing the provider info
# address must match the service of metal-provider
kubectl apply -f example/provider.yaml

# fast scaling mechanism for a raspi cluster
helm upgrade --install cluster-autoscaler cluster-autoscaler/cluster-autoscaler --values example/cluster-autoscaler.values.yaml
```
2. configure your values
  see 
2. deploy metal-provider
The easiest way to install is using the Helm chart:

```bash
helm upgrade --install metal-provider ./chart --values example/metal-provider.values.yaml
```
## Configuration

The provider is configured using a YAML file (default `/config.yaml`) or via Helm values.

### Example Configuration (`config.yaml`)

```yaml
server:
  port: 50051
  debug: true

kubernetes:
  drainNodes: true
  leaderElection:
    enabled: true

nodeGroups:
  metal-pool-1:
    min: 1
    max: 5
    broadcastAddress: "192.168.1.255"
    devices:
      - name: "node-1"
        mac: "00:11:22:33:44:55"
      - name: "node-2"
        mac: "00:11:22:33:44:56"
    template:
      capacity:
        cpu: "4"
        memory: "16Gi"
        pods: "110"
      labels:
        node-role.kubernetes.io/worker: ""

providers:
  # example for aruba switch
  - name: "switch-01"
    ip: "192.168.1.2"
    type: "aruba"
    credentials:
      username: "admin"
      password: "password"
    devices:
      1: # Port 1
        name: "node-3"
        group: "metal-pool-2"
```

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request.
