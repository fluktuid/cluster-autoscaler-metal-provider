# Security Policy

## Reporting a Vulnerability

If you discover a security vulnerability in this project, please report it by:

1. **Email**: Contact the maintainer directly
2. **GitHub Security Advisory**: Use the [Security tab](../../security/advisories/new) to report privately
3. **Do NOT** create a public issue for security vulnerabilities

We will respond within 48 hours and work with you to understand and address the issue.

## Supported Versions

## Security Measures

### Automated Security Scanning

All Docker images are automatically scanned for vulnerabilities:

- **Daily Scans**: Automated Trivy scans at 02:00 UTC
- **Pull Request Scans**: Security validation before merge
- **Build-time Scans**: Images scanned during CI/CD pipeline
- **SARIF Reports**: Results available in GitHub Security tab

### Vulnerability Severity

We follow standard CVE severity ratings:

| Severity | Response Time | Action |
|----------|---------------|--------|
| 🔴 **CRITICAL** | Immediate (< 24h) | Emergency patch release |
| 🟠 **HIGH** | 1-3 days | Priority fix in next release |
| 🟡 **MEDIUM** | 1-2 weeks | Scheduled fix |
| 🔵 **LOW** | Best effort | Fixed when convenient |

### Security Features

#### Docker Images

- ✅ **Official Base Images**: Alpine Linux and Debian from official sources
- ✅ **Minimal Attack Surface**: Only required packages installed
- ✅ **Image Signing**: All images signed with Cosign
- ✅ **Regular Updates**: Base images updated regularly
- ✅ **Non-root User**: Services run as unprivileged users where possible

#### Build Process

- ✅ **Dependency Scanning**: npm audit during build
- ✅ **Automated Patching**: Security updates applied automatically
- ✅ **Reproducible Builds**: Version-pinned dependencies
- ✅ **Supply Chain Security**: Verified sources only

#### Runtime Security

- ✅ **AppArmor Profiles**: Mandatory access control
- ✅ **Capability Dropping**: Minimal Linux capabilities
- ✅ **Network Isolation**: Only required ports exposed
- ✅ **Read-only Filesystem**: Where applicable

## Known Vulnerabilities

### Current Status

Check the [Security tab](../../security) for current vulnerability status.

### Recently Fixed



## Security Best Practices

### For Users

1. **Keep Updated**: Always use the latest addon version
2. **Review Logs**: Monitor addon logs for suspicious activity
3. **Network Segmentation**: Isolate addons on separate networks if possible
4. **Backup Regularly**: Maintain backups of addon configurations
5. **Review Permissions**: Only grant necessary permissions

### For Contributors

1. **Dependency Updates**: Keep dependencies up to date
2. **Code Review**: All PRs require review
3. **Security Testing**: Test security implications of changes
4. **Secrets Management**: Never commit secrets or credentials
5. **Least Privilege**: Follow principle of least privilege

## Security Contacts

- **Maintainer**: fluktuid
- **Repository**: https://github.com/fluktuid/cluster-autoscaler-metal-provider
- **Security Tab**: https://github.com/fluktuid/cluster-autoscaler-metal-provider/security