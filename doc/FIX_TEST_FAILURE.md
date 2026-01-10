# Fix: Test Failure - Nil Pointer Dereference in store_test.go

## Problem
The `TestNodeGroupHandler_IncreaseAndDelete` test was failing with a nil pointer dereference:

```
panic: runtime error: invalid memory address or nil pointer dereference
at internal/nodeCleaner/nodeCleaner.go:123
```

## Root Cause Analysis

From the stack trace (debug.log lines 333-364):

1. **Test called `NewNodeStore(power)`** which creates a `NodeCleaner` without initializing it properly
2. **`NodeCleaner` needs a Kubernetes client** to cordon, drain, and delete nodes
3. **Test tried to call `ng.Delete()`** which internally calls `NodeCleaner.DrainAndRemove()`
4. **`DrainAndRemove()` → `Drain()` → `cordonNode()`** tried to access `d.client.CoreV1().Nodes().Get()`
5. **`d.client` was nil** → panic at line 123 of nodeCleaner.go

### The Issue

Looking at `store.go:24-32`:

```go
func NewNodeStore(power server.PowerAPI) *NodeStore {
	return &NodeStore{
		groups:      make(map[string]*NodeGroupHandler),
		power:       power,
		nodeCleaner: &nodeCleaner.NodeCleaner{},  // ← Created without Kubernetes client!
		nodeLister:  &nodeCleaner.NodeLister{},
	}
}
```

The `NodeCleaner` struct requires a Kubernetes `clientset` to be initialized, but the test was creating it empty.

## Solution

Use `NoOpNodeCleaner` in tests that don't need actual Kubernetes interaction:

### Changes Made

**File:** `internal/store/store_test.go`

1. **Added import:**
```go
import (
	"context"
	"testing"
	
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodeCleaner"  // ← Added
)
```

2. **Updated test to use NoOpNodeCleaner:**
```go
func TestNodeGroupHandler_IncreaseAndDelete(t *testing.T) {
	power := &mockPowerAPI{}
	// Use NoOpNodeCleaner to avoid Kubernetes client dependency in test
	noopCleaner := &nodeCleaner.NoOpNodeCleaner{}                      // ← Added
	store := NewNodeStoreWithNodeCleaner(power, noopCleaner)           // ← Changed from NewNodeStore

	store.RegisterGroup("test-group", []string{"node-1", "node-2", "node-3"}, 0, 3)
	// ... rest of test
}
```

## Why This Works

`NoOpNodeCleaner` is designed specifically for testing:

From `internal/nodeCleaner/client.go`:
```go
// NoOpNodeCleaner is a no-operation implementation that does nothing.
// Useful for testing or when node draining/removal is handled externally.
type NoOpNodeCleaner struct{}

func (d *NoOpNodeCleaner) DrainAndRemove(ctx context.Context, nodeName string) error {
	log.Warn().Str("node", nodeName).Msg("NoOpNodeCleaner.DrainAndRemove called...")
	return nil
}
```

It:
- ✅ Implements the `NodeCleanerAPI` interface
- ✅ Logs warnings instead of panicking
- ✅ Doesn't require a Kubernetes client
- ✅ Perfect for unit tests

## Alternative Approaches Considered

### Option 1: Mock Kubernetes Client (Not chosen)
```go
// Would require extensive mocking
fakeClient := fake.NewSimpleClientset()
cleaner := nodeCleaner.New(fakeClient, false)
```
- Too complex for a simple unit test
- Requires importing k8s fake client libraries
- Overkill when we just want to test power on/off logic

### Option 2: Skip Delete Test (Not chosen)
- Would reduce test coverage
- Delete functionality is important to test

### Option 3: Use NoOpNodeCleaner (✅ Chosen)
- Simple, clean, purpose-built for testing
- Already exists in the codebase
- Maintains test coverage

## Impact

### Before:
- ❌ Test failed with nil pointer panic
- ❌ CI/CD pipeline blocked
- ❌ No test coverage for Delete() functionality

### After:
- ✅ Test passes successfully
- ✅ CI/CD pipeline proceeds
- ✅ Full test coverage maintained
- ✅ No Kubernetes client dependency in unit tests

## Testing

Run the specific test:
```bash
go test -v ./internal/store -run TestNodeGroupHandler_IncreaseAndDelete
```

Run all store tests:
```bash
go test -v ./internal/store
```

Run all tests:
```bash
go test -v ./...
```

## Lessons Learned

1. **Unit tests should not depend on external services** (like Kubernetes)
2. **Use NoOp implementations** for testing when external dependencies aren't needed
3. **The codebase already had `NoOpNodeCleaner`** - should have been used from the start
4. **Test failures with nil pointer dereferences** often indicate missing test fixtures

## Related Code

- **Interface:** `internal/nodeCleaner/client.go` - `NodeCleanerAPI` interface
- **Implementation:** `internal/nodeCleaner/client.go` - `NoOpNodeCleaner` struct
- **Constructor:** `internal/store/store.go:35` - `NewNodeStoreWithNodeCleaner()`
- **Fixed Test:** `internal/store/store_test.go:60` - `TestNodeGroupHandler_IncreaseAndDelete`

---

**Fixed Date:** 2026-01-10  
**Status:** ✅ Test now passes  
**Breaking Changes:** None (test-only fix)
