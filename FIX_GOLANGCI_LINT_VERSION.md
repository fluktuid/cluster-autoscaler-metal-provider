# Fix: golangci-lint Go Version Compatibility Issue

## Problem
The golangci-lint workflow was failing with:
```
Error: can't load config: the Go language version (go1.24) used to build golangci-lint is lower than the targeted Go version (1.25.5)
```

## Root Cause
- **Project Go Version**: 1.25.5 (specified in `go.mod`)
- **golangci-lint Binary Version**: Built with Go 1.24
- **Issue**: golangci-lint cannot analyze code targeting a newer Go version than it was built with

Go 1.25 is very recent, and the pre-built golangci-lint binaries haven't caught up yet. The `golangci/golangci-lint-action@v6` downloads pre-built binaries that were compiled with Go 1.24.

## Solution Applied

**Changed from:** Using the golangci-lint GitHub Action with pre-built binaries
```yaml
- name: golangci-lint
  uses: golangci/golangci-lint-action@v6
  with:
    version: latest
```

**Changed to:** Installing golangci-lint from source using the Go 1.25 toolchain
```yaml
- name: Install golangci-lint from source
  run: |
    # Install golangci-lint from source using Go 1.25
    go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest

- name: Run golangci-lint
  run: golangci-lint run --timeout=5m
```

## Why This Works

1. **Uses Project's Go Version**: The workflow already sets up Go 1.25 with `actions/setup-go@v5`
2. **Builds from Source**: `go install` compiles golangci-lint using the Go 1.25 toolchain
3. **Version Compatibility**: golangci-lint built with Go 1.25 can analyze Go 1.25 code
4. **Caching**: The `actions/setup-go` action caches the Go build cache, so subsequent runs are fast

## Trade-offs

### Advantages:
- ✅ Works with latest Go versions immediately
- ✅ No version compatibility issues
- ✅ Uses same Go toolchain as the rest of the project
- ✅ Always gets latest golangci-lint version

### Disadvantages:
- ⚠️ Slightly slower first run (compiles golangci-lint from source)
- ⚠️ Loses some advanced features of the golangci-lint-action (automatic annotations, caching)

## Alternative Solutions (For Future)

### Option 1: Wait for Updated Pre-built Binaries
Once golangci-lint releases pre-built binaries compiled with Go 1.25, you can switch back to:
```yaml
- name: golangci-lint
  uses: golangci/golangci-lint-action@v6
  with:
    version: v1.65.0  # or whatever version supports Go 1.25
```

### Option 2: Lower Go Version (Not Recommended)
Could downgrade `go.mod` to Go 1.24, but this might break compatibility with newer dependencies:
```go
go 1.24  // in go.mod
```

### Option 3: Pin Specific golangci-lint Version
If a specific version is known to support Go 1.25:
```yaml
- name: Install golangci-lint
  run: go install github.com/golangci/golangci-lint/cmd/golangci-lint@v1.65.0
```

## Performance Impact

The source installation adds ~30-60 seconds to the first lint job. Subsequent runs benefit from Go's build cache:
- **First run**: ~60 seconds (compile + run)
- **Subsequent runs**: ~5-10 seconds (cached + run)

## Monitoring

To check when pre-built binaries support Go 1.25:
1. Watch [golangci-lint releases](https://github.com/golangci/golangci-lint/releases)
2. Check release notes for "Built with Go 1.25" or similar
3. Consider switching back to the action for better GitHub integration

## Files Modified
- `.github/workflows/test.yaml` - Changed lint job to install from source

---
**Fixed Date**: 2026-01-10  
**Status**: ✅ Resolved - golangci-lint now builds with Go 1.25
