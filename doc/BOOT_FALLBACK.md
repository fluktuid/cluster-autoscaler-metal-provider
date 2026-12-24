# Boot fallback

Boot fallback is **opt-in**. It replaces a device which was requested by this provider but did not become Kubernetes `Ready` within the boot timeout. It requires a spare in the same node group with a readable, disabled PoE port. It does not adopt ports that were already enabled before fallback started: their ownership and boot start time are unknown. Wake-on-LAN-only devices cannot be used because their power state cannot be verified or switched off.

## Enable with Helm

```yaml
leaderElection:
  enabled: true
config:
  nodeManager:
    fallback:
      enabled: true
      interval: 1m
      bootTimeout: 5m
      readyDuration: 1m
      cooldown: 1h
      maxAttempts: 3
      # Do not enable without an independent fence preventing a late join.
      allowUnregisteredPowerOff: false
```

`maxAttempts` counts the original device, so the default allows two replacements. A replacement temporarily adds a powered physical machine without increasing the autoscaler's logical group target. Several failed starts can therefore temporarily exceed the configured group size in *physical power usage*. Provide adequate power and spare capacity. A replacement must remain Ready for `readyDuration` before retirement of a failed device.

The chart adds a gRPC readiness probe so its Service only selects the active leader and grants access to a release-specific state ConfigMap. Without Helm, configure `kubernetes.leaderElection.enabled: true`, `kubernetes.drainNodes: true`, `POD_NAMESPACE`, and permission to get/create/update the configured `nodeManager.fallback.stateConfigMap`. Do not share that ConfigMap or device pool with a different provider deployment. The ConfigMap contains recovery state; do not edit or delete it while the provider runs. Back it up before migration. Loss of this state loses cooldowns and cannot safely reconstruct power-on requests. Disabling fallback also stops enforcement of this state; reconcile outstanding devices manually before disabling it.

The feature currently supports **single-cluster mode only**; enabling it in multi-cluster mode fails startup. It requires unique device mappings and Kubernetes node `spec.providerID` values exactly equal to the corresponding configured device names. Node identity errors, a Kubernetes API failure, or a state journal error stop fallback actions. Use the incident guidance in [VARDY_AUTOSCALER_INCIDENT.md](VARDY_AUTOSCALER_INCIDENT.md) to correct existing identities first.

## Safe retirement and recovery

* If a failed device joins late, the provider drains it, respecting disruption budgets, checks that the same node is still cordoned and that the replacement is still Ready, powers it off, and removes only the drained node UID. Failed drains or API errors leave it on.
* A device which never registered remains powered on by default, even after its replacement is Ready. An operator can verify and switch it off; the controller then observes the off port and begins its cooldown. `allowUnregisteredPowerOff: true` permits automatic shutdown only when operators have independently fenced the device against late registration and workloads. A Kubernetes API check alone cannot eliminate the race between a check and a late join.
* Failed devices are quarantined for `cooldown` after confirmed shutdown. While retiring, they and their direct replacements cannot be removed through ordinary autoscaler scale-down. If attempts are exhausted or no safe spare exists, the provider logs the problem and stops trying new devices until conditions change. Inspect logs and switch state; do not repeatedly restart or power-cycle devices blindly.
* Pending starts, replacements and cooldowns are journaled before power actions and recovered on provider restart. In-flight switch requests may still have an uncertain outcome after a network interruption or leadership loss; the controller checks switch state before retrying. Node groups and fallback configuration changes require a provider restart while fallback is enabled.
* The old automatic PoE boot-retry checker is disabled while fallback is enabled, so it cannot power-cycle the same device concurrently. The fallback loop only runs on the leader. Fallback does not fix unrelated Kubernetes API/etcd latency or autoscaler leader-election failures.

The provider must be rebuilt and deployed to activate this feature. Enabling the chart value alone does not update an existing running image.
