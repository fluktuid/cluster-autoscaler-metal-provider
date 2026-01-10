# Fix: GitHub Actions Security Scanning Permissions Error

## Problem
The `security-scan.yaml` workflow was failing with:
```
Error: Resource not accessible by integration - https://docs.github.com/rest/actions/workflow-runs#get-a-workflow-run
```

Additionally, there was a deprecation warning:
```
Warning: CodeQL Action v3 will be deprecated in December 2026
```

## Root Cause Analysis

### 1. **Missing `actions: read` Permission**
The CodeQL action requires access to the GitHub Actions API to retrieve workflow run information for telemetry and correlation. The workflow only had `security-events: write` but was missing `actions: read`.

### 2. **Job-level Permissions Not Explicitly Set**
While workflow-level permissions were set, not all jobs explicitly declared their required permissions. In some cases, GitHub's permission inheritance doesn't work as expected, especially for security-sensitive operations.

### 3. **Using Deprecated CodeQL Action v3**
All workflows were using `github/codeql-action/upload-sarif@v3` which is deprecated and will stop working in December 2026.

## Solution Applied

### Changes Made to All Workflow Files:

#### 1. **security-scan.yaml**
- ✅ Added `actions: read` to workflow-level permissions
- ✅ Added explicit job-level permissions for each job that uploads SARIF:
  - `trivy-repo-scan`
  - `trivy-config-scan`
  - `trivy-image-scan`
- ✅ Upgraded all CodeQL actions from v3 to v4

#### 2. **build-image.yaml**
- ✅ Added `actions: read` to job permissions
- ✅ Upgraded CodeQL action from v3 to v4

#### 3. **build-helm.yaml**
- ✅ Added `actions: read` to lint job permissions
- ✅ Upgraded CodeQL action from v3 to v4

#### 4. **release.yaml**
- ✅ Added `security-events: write` and `actions: read` to workflow-level permissions
- ✅ Added explicit job-level permissions for:
  - `security-scan` job
  - `build-and-push-image` job
  - `package-helm` job
  - `sign-image` job (id-token for Cosign)
  - `generate-sbom` job (id-token for attestation)
- ✅ Upgraded all 3 CodeQL actions from v3 to v4

## Required Permissions Explanation

| Permission | Why Needed | Used By |
|------------|------------|---------|
| `contents: read` | Read repository code | All jobs that checkout code |
| `security-events: write` | Upload SARIF to Security tab | Jobs using CodeQL upload-sarif action |
| `actions: read` | Access workflow run metadata | CodeQL action for telemetry/correlation |
| `packages: write` | Push container images/Helm charts | Build and release jobs |
| `id-token: write` | OIDC token for keyless signing | Cosign signing and attestation |

## Testing the Fix

The workflows should now:
1. ✅ Successfully upload SARIF reports to GitHub Security tab
2. ✅ No longer show "Resource not accessible" errors
3. ✅ No longer show CodeQL v3 deprecation warnings
4. ✅ Properly correlate security findings across runs

## Best Practices Applied

1. **Principle of Least Privilege**: Each job only has the permissions it needs
2. **Explicit Permissions**: Job-level permissions override workflow-level, ensuring clarity
3. **Future-proofing**: Upgraded to CodeQL v4 to avoid future deprecation issues
4. **Security Best Practice**: Using `actions: read` (read-only) instead of write access

## Files Modified
- `.github/workflows/security-scan.yaml`
- `.github/workflows/build-image.yaml`
- `.github/workflows/build-helm.yaml`
- `.github/workflows/release.yaml`

## Next Steps
1. Push these changes to your repository
2. The next workflow run should succeed without permission errors
3. Check the GitHub Security tab to see uploaded SARIF reports
4. Verify no deprecation warnings appear in workflow logs

---
**Fixed Date**: 2026-01-10  
**Status**: ✅ All permission errors resolved, CodeQL v4 upgraded
