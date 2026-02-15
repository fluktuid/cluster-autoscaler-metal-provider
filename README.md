# Cluster Autoscaler Metal Provider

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

## Security

This project implements multiple security best practices:

- **Container Image Signing**: All released images are signed with [Cosign/Sigstore](https://sigstore.dev)
- **SBOM (Software Bill of Materials)**: Each release includes SPDX and CycloneDX SBOMs
- **Vulnerability Scanning**: Automated daily scans with [Trivy](https://github.com/aquasecurity/trivy)
- **Dependency Scanning**: Go vulnerabilities checked with `govulncheck`
- **Minimal Attack Surface**: Distroless base image with non-root user (UID 65532)
- **Security Context**: Runs with dropped capabilities and read-only root filesystem

### Verifying Container Images

All released container images are signed with Cosign. To verify an image:

```bash
# Install cosign
# https://docs.sigstore.dev/cosign/installation/

# Verify the image signature (keyless verification)
cosign verify \
  --certificate-identity-regexp="https://github.com/fluktuid/cluster-autoscaler-metal-provider" \
  --certificate-oidc-issuer="https://token.actions.githubusercontent.com" \
  ghcr.io/fluktuid/cluster-autoscaler-metal-provider:v0.1.0

# Verify and display the SBOM attestation
cosign verify-attestation \
  --type spdxjson \
  --certificate-identity-regexp="https://github.com/fluktuid/cluster-autoscaler-metal-provider" \
  --certificate-oidc-issuer="https://token.actions.githubusercontent.com" \
  ghcr.io/fluktuid/cluster-autoscaler-metal-provider:v0.1.0
```

### Security Best Practices

When deploying this provider:

1. **Use Specific Image Tags**: Never use `latest` in production. Use semantic versions (e.g., `v0.1.0`)
2. **Verify Image Signatures**: Always verify image signatures before deployment
3. **Review SBOM**: Check the Software Bill of Materials for dependencies
4. **Monitor Security Advisories**: Watch the GitHub Security tab for vulnerabilities
5. **Credentials Management**: Prefer Kubernetes Secrets for provider credentials (see [Credentials from Kubernetes Secret](#credentials-from-kubernetes-secret)) instead of storing them in the ConfigMap

For security issues, see [SECURITY.md](SECURITY.md).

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

Or install from the OCI registry:

```bash
# Install specific version (recommended)
helm install metal-provider oci://ghcr.io/fluktuid/charts/cluster-autoscaler-metal-provider --version 0.1.0

# Or latest version (not recommended for production)
helm install metal-provider oci://ghcr.io/fluktuid/charts/cluster-autoscaler-metal-provider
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

### Credentials from Kubernetes Secret

To avoid storing provider credentials in the ConfigMap, you can use a Kubernetes Secret and mount it as environment variables:

1. Create a Secret with keys `username` and `password` (or custom keys):

   ```bash
   kubectl create secret generic metal-provider-credentials \
     --from-literal=username=admin \
     --from-literal=password=your-secret-password
   ```

2. When using the Helm chart, set `credentialsSecret` in your values and leave `credentials` empty in `config.providers`:

   ```yaml
   credentialsSecret:
     name: metal-provider-credentials
     usernameKey: username   # optional, default: username
     passwordKey: password   # optional, default: password

   config:
     providers:
       - name: "switch-01"
         ip: "192.168.1.2"
         type: "aruba"   # or hp-switch
         # credentials left empty; app uses METAL_PROVIDER_USERNAME / METAL_PROVIDER_PASSWORD from the Secret
         credentials:
           username: ""
           password: ""
         devices:
           1: { name: "node-3", group: "metal-pool-2" }
   ```

   The application reads `METAL_PROVIDER_USERNAME` and `METAL_PROVIDER_PASSWORD` from the environment when a provider's credentials are empty.

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request.
