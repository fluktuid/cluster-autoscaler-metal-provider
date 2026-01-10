# Security Policy

## Reporting a Vulnerability

If you discover a security vulnerability in this project, please report it by:

1. **Email**: Contact the maintainer directly
2. **GitHub Security Advisory**: Use the [Security tab](../../security/advisories/new) to report privately
3. **Do NOT** create a public issue for security vulnerabilities

We will respond within 48 hours and work with you to understand and address the issue.

## Supported Versions

| Version | Supported          | Status |
| ------- | ------------------ | ------ |
| 0.1.x   | :white_check_mark: | Active |
| < 0.1   | :x:                | Not Released |

We support the latest minor version with security patches. Major versions are supported for 6 months after the next major version is released.

## Security Measures

### Automated Security Scanning

All container images, dependencies, and configurations are automatically scanned for vulnerabilities:

- **Daily Scans**: Automated Trivy scans at 02:00 UTC
- **Pull Request Scans**: Security validation before merge
- **Build-time Scans**: Images scanned during CI/CD pipeline
- **Go Vulnerability Scanning**: `govulncheck` runs on every build
- **Dependency Review**: Automated dependency vulnerability checks on PRs
- **SARIF Reports**: Results available in GitHub Security tab
- **Multi-layer Scanning**: Repository files, container images, and Helm charts

### Vulnerability Severity

We follow standard CVE severity ratings:

| Severity | Response Time | Action |
|----------|---------------|--------|
| 🔴 **CRITICAL** | Immediate (< 24h) | Emergency patch release |
| 🟠 **HIGH** | 1-3 days | Priority fix in next release |
| 🟡 **MEDIUM** | 1-2 weeks | Scheduled fix |
| 🔵 **LOW** | Best effort | Fixed when convenient |

### Security Features

#### Container Images

- ✅ **Distroless Base Image**: Google's distroless/static for minimal attack surface
- ✅ **Image Signing**: All released images signed with Cosign/Sigstore (keyless)
- ✅ **SBOM Generation**: Software Bill of Materials in SPDX and CycloneDX formats
- ✅ **SBOM Attestation**: SBOMs cryptographically attached to images
- ✅ **Non-root User**: Runs as UID 65532 (nonroot user)
- ✅ **Read-only Root Filesystem**: Container filesystem is read-only
- ✅ **Multi-architecture**: Built for amd64 and arm64 with identical security

#### Build Process

- ✅ **Vulnerability Scanning**: Trivy and govulncheck on every build
- ✅ **Dependency Verification**: Go module checksums verified
- ✅ **Reproducible Builds**: Version-pinned dependencies in go.mod
- ✅ **Supply Chain Security**: SLSA provenance with Sigstore
- ✅ **Automated Security Updates**: Renovate bot for dependency updates

#### Runtime Security (Kubernetes)

- ✅ **Security Context**: AllowPrivilegeEscalation=false, capabilities dropped
- ✅ **Seccomp Profile**: RuntimeDefault profile enforced
- ✅ **RBAC**: Least-privilege ClusterRole with specific verbs
- ✅ **Leader Election**: High availability without privilege escalation
- ✅ **Network Isolation**: Only gRPC port exposed (50051)

### Image Verification

All released container images are signed with Cosign. To verify:

```bash
# Install cosign (https://docs.sigstore.dev/cosign/installation/)

# Verify image signature (keyless)
cosign verify \
  --certificate-identity-regexp="https://github.com/fluktuid/cluster-autoscaler-metal-provider" \
  --certificate-oidc-issuer="https://token.actions.githubusercontent.com" \
  ghcr.io/fluktuid/cluster-autoscaler-metal-provider:v0.1.0

# Verify and extract SBOM
cosign verify-attestation \
  --type spdxjson \
  --certificate-identity-regexp="https://github.com/fluktuid/cluster-autoscaler-metal-provider" \
  --certificate-oidc-issuer="https://token.actions.githubusercontent.com" \
  ghcr.io/fluktuid/cluster-autoscaler-metal-provider:v0.1.0 | jq -r .payload | base64 -d | jq
```

### SBOM (Software Bill of Materials)

Each release includes SBOM files for supply chain transparency:

- **Format**: SPDX JSON and CycloneDX JSON
- **Location**: GitHub Release assets
- **Attestation**: Cryptographically signed and attached to container images
- **Tools**: Generated with [Syft](https://github.com/anchore/syft)

Download SBOM from releases:

```bash
# Download SBOM from GitHub release
wget https://github.com/fluktuid/cluster-autoscaler-metal-provider/releases/download/v0.1.0/sbom-spdx.json
wget https://github.com/fluktuid/cluster-autoscaler-metal-provider/releases/download/v0.1.0/sbom-cyclonedx.json
```

## Known Vulnerabilities

### Current Status

Check the [Security tab](../../security) for current vulnerability status.

### Recently Fixed



## Security Best Practices

### For Users

1. **Use Specific Versions**: Never use `latest` tag in production - use semantic versions (e.g., `v0.1.0`)
2. **Verify Image Signatures**: Always verify Cosign signatures before deployment
3. **Review SBOM**: Check Software Bill of Materials for known vulnerable dependencies
4. **Monitor Security Tab**: Watch GitHub Security tab for vulnerability alerts
5. **Credentials Management**: 
   - **⚠️ IMPORTANT**: Provider credentials (switch/BMC passwords) are stored in ConfigMaps
   - For production: Consider using Kubernetes Secrets or external secret management (Vault, AWS Secrets Manager, External Secrets Operator)
6. **Network Policies**: Implement NetworkPolicies to restrict pod-to-pod communication
7. **Keep Updated**: Update to latest patch versions promptly when security fixes are released
8. **Review Logs**: Monitor application logs for suspicious activity
9. **Resource Limits**: Ensure proper resource limits are set to prevent DoS

### For Contributors

1. **Dependency Updates**: Keep dependencies up to date via Renovate PRs
2. **Code Review**: All PRs require maintainer review and passing security scans
3. **Security Testing**: Test security implications of changes
4. **Secrets Management**: Never commit secrets, credentials, or API keys
5. **Least Privilege**: Follow principle of least privilege in RBAC and code
6. **Vulnerability Disclosure**: Report security issues privately via GitHub Security Advisories
7. **Sign Commits**: Consider signing your commits with GPG

## Security Contacts

- **Maintainer**: fluktuid
- **Repository**: https://github.com/fluktuid/cluster-autoscaler-metal-provider
- **Security Tab**: https://github.com/fluktuid/cluster-autoscaler-metal-provider/security