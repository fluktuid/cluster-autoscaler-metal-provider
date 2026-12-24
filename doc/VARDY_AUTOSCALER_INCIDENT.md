# Vardy autoscaler incident and recovery

## Observed on 2026-12-23

The autoscaler container's previous exit was `lost master` after it could not renew its Kubernetes leader-election lease. Provider gRPC calls and Kubernetes API requests also timed out in the preceding minute. The logs do not establish which source of cluster/API latency caused that particular lease failure. The pod also has recurring liveness-probe failures. Its last termination was exit 255, not OOMKilled.

A separate, confirmed provider identity problem is causing destructive churn:

* `vardy-w0` and `vardy-w7` have empty `spec.providerID`, while the provider reports their device names as instance IDs.
* Cluster Autoscaler 1.34.2 compares each instance ID to Kubernetes node `spec.providerID`, not to the node name. It therefore treats both live workers as unregistered instances.
* The autoscaler repeatedly requests removal of `vardy-w7`. The provider tries to drain that live node; Rancher's disruption budget blocks one of the evictions, but earlier evictions in each attempt may already have succeeded. The autoscaler and provider themselves are running on that worker.
* Provider logs show repeated attempts to power on `vardy-w1` and `vardy-w2`, while periodic synchronization resets the group target to the registered-node count before those machines register. Whether those devices actually boot successfully requires separate hardware investigation.

This activity can add load, but the available evidence does not prove that it caused all 46 autoscaler restarts.

## Recovery before resuming autoscaling

1. **Stop further autoscaler-driven scaling and node removals using the cluster's normal operational controls**, and review workloads on `vardy-w7`. Do not bypass the Rancher disruption budget. Stopping only scale-down is insufficient: unregistered-instance cleanup can also request removal.
2. Inventory every configured device, its actual Kubernetes node name, its current provider ID, and its power/boot state. Confirm device-to-node mappings and uniqueness before changing identities. The provider reports the configured **device name** as the instance ID; each managed node's `spec.providerID` must be exactly that value. Do not overwrite IDs managed by another cloud controller. Configure node provisioning so the ID remains correct after re-registration, then update existing nodes using the cluster's approved process.
3. Build and deploy the reviewed provider change, ensuring its service account can list nodes. Until identities match and the API is accessible, node-instance listing and scale operations fail closed. Verify gRPC errors and node IDs before re-enabling autoscaling. Do not deploy the floating `latest` tag without verifying the image digest.
4. Check why requested workers are not registering and reconcile their real power state. In-memory pending requests survive periodic synchronization and configuration reload, but **not a provider process restart**; assess powered devices manually after a restart. The provider rejects autoscaler synthetic-node deletion requests, including genuinely failed boot attempts: verify and clean those up manually until safe automated handling is implemented.
5. Investigate API/etcd and node latency, CPU throttling, leader-election renewals and liveness-probe failures independently. Review the autoscaler version (1.34.2 versus Kubernetes 1.37.1), resource settings, and unusually aggressive scale-down delays. The provider fix alone is not proof that leader-election failures are resolved.

No cluster configuration was changed as part of this investigation.
