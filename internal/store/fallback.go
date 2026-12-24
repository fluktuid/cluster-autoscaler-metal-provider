package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/config"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// PowerStateReader reports whether a device's switch port is enabled.
type PowerStateReader interface {
	GetDevicePoEState(context.Context, string) (bool, error)
}

type fallbackRecord struct {
	Group          string    `json:"group"`
	Device         string    `json:"device"`
	Phase          string    `json:"phase"` // starting, ready, retiring, quarantined, removing
	StartedAt      time.Time `json:"startedAt,omitempty"`
	ReadySince     time.Time `json:"readySince,omitempty"`
	CooldownUntil  time.Time `json:"cooldownUntil,omitempty"`
	Replacement    string    `json:"replacement,omitempty"`
	Attempts       int       `json:"attempts,omitempty"`
	PowerIssued    bool      `json:"powerIssued,omitempty"`
	ShutdownIntent bool      `json:"shutdownIntent,omitempty"`
}

type fallbackState struct {
	Version int                       `json:"version"`
	Records map[string]fallbackRecord `json:"records"`
}

// FallbackJournal is the durable state store. Save must fail on concurrent writes.
type FallbackJournal interface {
	Load(context.Context) (fallbackState, error)
	Save(context.Context, fallbackState) error
}

type configMapJournal struct {
	client                   kubernetes.Interface
	namespace, name, version string
}

func (j *configMapJournal) Load(ctx context.Context) (fallbackState, error) {
	cm, err := j.client.CoreV1().ConfigMaps(j.namespace).Get(ctx, j.name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		cm, err = j.client.CoreV1().ConfigMaps(j.namespace).Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: j.name}, Data: map[string]string{"state.json": `{"version":1,"records":{}}`}}, metav1.CreateOptions{})
	}
	if err != nil {
		return fallbackState{}, err
	}
	var state fallbackState
	if err := json.Unmarshal([]byte(cm.Data["state.json"]), &state); err != nil {
		return fallbackState{}, fmt.Errorf("decode fallback state: %w", err)
	}
	if state.Version != 1 || state.Records == nil {
		return fallbackState{}, fmt.Errorf("unsupported or incomplete fallback state")
	}
	j.version = cm.ResourceVersion
	return state, nil
}

func (j *configMapJournal) Save(ctx context.Context, state fallbackState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	cm, err := j.client.CoreV1().ConfigMaps(j.namespace).Get(ctx, j.name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if cm.ResourceVersion != j.version {
		return fmt.Errorf("fallback state changed by another writer")
	}
	if cm.Data == nil {
		cm.Data = make(map[string]string)
	}
	cm.Data["state.json"] = string(data)
	cm, err = j.client.CoreV1().ConfigMaps(j.namespace).Update(ctx, cm, metav1.UpdateOptions{})
	if err != nil {
		return err
	}
	j.version = cm.ResourceVersion
	return nil
}

// FallbackController manages boot attempts and quarantines. It must only run on
// the active leader; all state changes are journaled before power operations.
type FallbackController struct {
	store      *NodeStore
	powerState PowerStateReader
	journal    FallbackJournal
	options    config.FallbackConfig
	mu         sync.Mutex
	state      fallbackState
	loaded     bool
	now        func() time.Time
}

// NewFallbackController creates a controller backed by a ConfigMap in the pod namespace.
func NewFallbackController(s *NodeStore, powerState PowerStateReader, client kubernetes.Interface, opts config.FallbackConfig) (*FallbackController, error) {
	if s == nil || powerState == nil || client == nil {
		return nil, fmt.Errorf("fallback requires a node store, power state reader and Kubernetes client")
	}
	if opts.Interval <= 0 || opts.BootTimeout <= 0 || opts.ReadyDuration < 0 || opts.Cooldown <= 0 || opts.MaxAttempts < 1 || opts.StateConfigMap == "" {
		return nil, fmt.Errorf("invalid fallback configuration")
	}
	ns := os.Getenv("POD_NAMESPACE")
	if ns == "" {
		return nil, fmt.Errorf("POD_NAMESPACE is required for fallback state")
	}
	return &FallbackController{store: s, powerState: powerState, journal: &configMapJournal{client: client, namespace: ns, name: opts.StateConfigMap}, options: opts, now: time.Now}, nil
}

func recordKey(group, device string) string { return group + "\x00" + device }

// Initialize loads durable state and restores outstanding targets before serving gRPC.
func (f *FallbackController) Initialize(ctx context.Context) error {
	f.mu.Lock()
	state, err := f.journal.Load(ctx)
	if err != nil {
		f.mu.Unlock()
		return fmt.Errorf("load fallback state: %w", err)
	}
	f.mu.Unlock()
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	owners := make(map[string]string)
	for id, group := range f.store.groups {
		for _, device := range group.devices {
			if device == "" {
				return fmt.Errorf("node group %s contains an empty device name", id)
			}
			if owner, ok := owners[device]; ok {
				return fmt.Errorf("device %s occurs in both %s and %s", device, owner, id)
			}
			owners[device] = id
		}
	}
	for device := range owners {
		for other := range owners {
			if device != other && strings.HasSuffix(device, other) {
				return fmt.Errorf("ambiguous device names %q and %q", device, other)
			}
		}
	}
	for key, rec := range state.Records {
		group, ok := f.store.groups[rec.Group]
		if !ok || rec.Device == "" || group.extractDeviceName(rec.Device) != rec.Device || key != recordKey(rec.Group, rec.Device) {
			return fmt.Errorf("invalid fallback state for device %s/%s", rec.Group, rec.Device)
		}
		switch rec.Phase {
		case "starting":
			if rec.StartedAt.IsZero() || rec.Attempts < 1 {
				return fmt.Errorf("invalid boot record for %s", rec.Device)
			}
		case "ready", "removing":
		case "retiring":
			if rec.Replacement == "" || rec.Replacement == rec.Device || group.extractDeviceName(rec.Replacement) != rec.Replacement {
				return fmt.Errorf("invalid replacement for %s", rec.Device)
			}
		case "quarantined":
			if rec.CooldownUntil.IsZero() {
				return fmt.Errorf("invalid quarantine for %s", rec.Device)
			}
		default:
			return fmt.Errorf("unknown fallback phase %q for %s", rec.Phase, rec.Device)
		}
	}
	f.mu.Lock()
	f.state, f.loaded = state, true
	f.mu.Unlock()
	f.store.fallback = f
	for _, group := range f.store.groups {
		group.fallback = f
	}
	for _, rec := range state.Records {
		if rec.Phase != "starting" && rec.Phase != "ready" {
			continue
		}
		group, ok := f.store.groups[rec.Group]
		if !ok || group.extractDeviceName(rec.Device) != rec.Device {
			return fmt.Errorf("fallback state references unknown device %s/%s", rec.Group, rec.Device)
		}
		group.mu.Lock()
		group.nodes[rec.Device] = true
		if rec.Phase == "starting" {
			group.pending[rec.Device] = true
		}
		group.mu.Unlock()
	}
	return nil
}

// update writes an entire new state before exposing it in memory.
func (f *FallbackController) update(ctx context.Context, fn func(map[string]fallbackRecord) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.loaded {
		return fmt.Errorf("fallback state not initialized")
	}
	next := fallbackState{Version: 1, Records: make(map[string]fallbackRecord, len(f.state.Records))}
	for k, v := range f.state.Records {
		next.Records[k] = v
	}
	if err := fn(next.Records); err != nil {
		return err
	}
	if err := f.journal.Save(ctx, next); err != nil {
		return fmt.Errorf("persist fallback state: %w", err)
	}
	f.state = next
	return nil
}

func (f *FallbackController) snapshot() map[string]fallbackRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]fallbackRecord, len(f.state.Records))
	for k, v := range f.state.Records {
		out[k] = v
	}
	return out
}

func (f *FallbackController) isRetiring(group, device string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.state.Records[recordKey(group, device)]
	return ok && (r.Phase == "retiring" || r.Phase == "quarantined" || r.Phase == "removing")
}

// deleteBlocked prevents autoscaler scale-down from interrupting a replacement.
func (f *FallbackController) deleteBlocked(group, device string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.state.Records {
		if r.Group == group && r.Phase == "retiring" && (r.Device == device || r.Replacement == device) {
			return true
		}
	}
	return false
}

func (f *FallbackController) eligible(ctx context.Context, group, device string, nodes []corev1.Node) bool {
	f.mu.Lock()
	r, exists := f.state.Records[recordKey(group, device)]
	f.mu.Unlock()
	if exists && (r.Phase != "quarantined" || f.now().Before(r.CooldownUntil)) {
		return false
	}
	for _, node := range nodes {
		if strings.HasSuffix(node.Name, device) || node.Spec.ProviderID == device {
			return false
		}
	}
	on, err := f.powerState.GetDevicePoEState(ctx, device)
	if err != nil {
		log.Warn().Err(err).Str("device", device).Msg("cannot verify spare power state")
		return false
	}
	return !on
}

func (f *FallbackController) nodeObjects(ctx context.Context) ([]corev1.Node, error) {
	l, ok := f.store.nodeLister.(interface {
		ListNodeObjects(context.Context) ([]corev1.Node, error)
	})
	if !ok {
		return nil, fmt.Errorf("node identity lookup unavailable")
	}
	return l.ListNodeObjects(ctx)
}

func (f *FallbackController) begin(ctx context.Context, group, device string) error {
	return f.update(ctx, func(records map[string]fallbackRecord) error {
		key := recordKey(group, device)
		if r, ok := records[key]; ok && (r.Phase != "quarantined" || f.now().Before(r.CooldownUntil)) {
			return fmt.Errorf("device %s is unavailable", device)
		}
		records[key] = fallbackRecord{Group: group, Device: device, Phase: "starting", StartedAt: f.now(), Attempts: 1}
		return nil
	})
}

func (f *FallbackController) issued(ctx context.Context, group, device string) error {
	return f.update(ctx, func(records map[string]fallbackRecord) error {
		key := recordKey(group, device)
		r, ok := records[key]
		if !ok || r.Phase != "starting" {
			return fmt.Errorf("no starting record for %s", device)
		}
		r.PowerIssued = true
		r.StartedAt = f.now()
		records[key] = r
		return nil
	})
}

func (f *FallbackController) quarantine(ctx context.Context, key string) error {
	return f.update(ctx, func(records map[string]fallbackRecord) error {
		v, ok := records[key]
		if !ok || v.Phase != "retiring" || v.Replacement == "" {
			return fmt.Errorf("invalid retirement record")
		}
		for k, previous := range records {
			if previous.Group == v.Group && previous.Phase == "retiring" && previous.Replacement == v.Device {
				previous.Replacement = v.Replacement
				records[k] = previous
			}
		}
		v.Phase = "quarantined"
		v.CooldownUntil = f.now().Add(f.options.Cooldown)
		records[key] = v
		return nil
	})
}

func (f *FallbackController) beforeDelete(ctx context.Context, group, device string) error {
	return f.update(ctx, func(records map[string]fallbackRecord) error {
		key := recordKey(group, device)
		r, ok := records[key]
		if ok {
			r.Phase = "removing"
			records[key] = r
		}
		return nil
	})
}
func (f *FallbackController) forget(ctx context.Context, group, device string) error {
	return f.update(ctx, func(records map[string]fallbackRecord) error { delete(records, recordKey(group, device)); return nil })
}

// Run periodically reconciles boot attempts until leadership is lost.
func (f *FallbackController) Run(ctx context.Context) {
	f.reconcile(ctx)
	t := time.NewTicker(f.options.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f.reconcile(ctx)
		}
	}
}

func (f *FallbackController) reconcile(ctx context.Context) {
	for _, id := range f.store.GroupIDs() {
		if ctx.Err() != nil {
			return
		}
		ng, err := f.store.NodeGroup(id)
		if err != nil {
			continue
		}
		if err := ng.(*NodeGroupHandler).reconcileFallback(ctx); err != nil {
			log.Error().Err(err).Str("group", id).Msg("fallback reconciliation failed")
		}
	}
}

func ready(node corev1.Node) bool {
	if node.DeletionTimestamp != nil || node.Spec.Unschedulable {
		return false
	}
	for _, c := range node.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

func readyStable(node corev1.Node, observed time.Time, now time.Time, duration time.Duration) bool {
	if !ready(node) || observed.IsZero() {
		return false
	}
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady && condition.LastTransitionTime.Time.After(observed) {
			observed = condition.LastTransitionTime.Time
		}
	}
	return !now.Before(observed) && now.Sub(observed) >= duration
}

func matchingNode(group *NodeGroupHandler, device string, nodes []corev1.Node) (*corev1.Node, error) {
	var match *corev1.Node
	for i := range nodes {
		if group.extractDeviceName(nodes[i].Name) != device && nodes[i].Spec.ProviderID != device {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("multiple Kubernetes nodes match device %s", device)
		}
		if nodes[i].Spec.ProviderID != device {
			return nil, fmt.Errorf("node %s has mismatched providerID", nodes[i].Name)
		}
		match = &nodes[i]
	}
	return match, nil
}

func (h *NodeGroupHandler) reconcileFallback(ctx context.Context) error {
	f := h.fallback
	if f == nil {
		return nil
	}
	h.opMu.Lock()
	defer h.opMu.Unlock()
	nodes, err := f.nodeObjects(ctx)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		device := h.extractDeviceName(node.Name)
		if device != "" && node.Spec.ProviderID != device {
			return fmt.Errorf("node %s has providerID %q; expected %q", node.Name, node.Spec.ProviderID, device)
		}
	}
	records := f.snapshot()
	keys := make([]string, 0, len(records))
	for k, r := range records {
		if r.Group == h.id {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r, ok := f.snapshot()[key]
		if !ok {
			continue
		}
		node, err := matchingNode(h, r.Device, nodes)
		if err != nil {
			return err
		}
		switch r.Phase {
		case "starting":
			if node != nil && ready(*node) {
				if err := f.update(ctx, func(m map[string]fallbackRecord) error {
					v := m[key]
					v.Phase = "ready"
					v.ReadySince = f.now()
					m[key] = v
					return nil
				}); err != nil {
					return err
				}
				h.mu.Lock()
				delete(h.pending, r.Device)
				h.mu.Unlock()
				continue
			}
			if !r.PowerIssued {
				on, err := f.powerState.GetDevicePoEState(ctx, r.Device)
				if err != nil {
					return err
				}
				if !on {
					if err := h.power.PowerOn(ctx, r.Device); err != nil {
						log.Warn().Err(err).Str("device", r.Device).Msg("boot power request failed")
						if f.now().Sub(r.StartedAt) < f.options.BootTimeout {
							continue
						}
					} else {
						on = true
					}
				}
				if on {
					if err := f.issued(ctx, h.id, r.Device); err != nil {
						return err
					}
					continue
				}
			}
			if f.now().Sub(r.StartedAt) < f.options.BootTimeout {
				continue
			}
			if r.Attempts >= f.options.MaxAttempts {
				log.Error().Str("group", h.id).Str("device", r.Device).Msg("fallback attempts exhausted")
				continue
			}
			var candidate string
			for _, dev := range h.devices {
				h.mu.RLock()
				active := h.nodes[dev]
				h.mu.RUnlock()
				if !active && f.eligible(ctx, h.id, dev, nodes) {
					candidate = dev
					break
				}
			}
			if candidate == "" {
				log.Warn().Str("group", h.id).Str("device", r.Device).Msg("no safe fallback device available")
				continue
			}
			if err := f.update(ctx, func(m map[string]fallbackRecord) error {
				old := m[key]
				if old.Phase != "starting" {
					return fmt.Errorf("fallback state changed")
				}
				old.Phase = "retiring"
				old.Replacement = candidate
				m[key] = old
				m[recordKey(h.id, candidate)] = fallbackRecord{Group: h.id, Device: candidate, Phase: "starting", StartedAt: f.now(), Attempts: old.Attempts + 1}
				return nil
			}); err != nil {
				return err
			}
			h.mu.Lock()
			delete(h.nodes, r.Device)
			delete(h.pending, r.Device)
			h.nodes[candidate] = true
			h.pending[candidate] = true
			h.mu.Unlock()
			log.Warn().Str("group", h.id).Str("failed", r.Device).Str("replacement", candidate).Msg("starting fallback device")
			if err := h.power.PowerOn(ctx, candidate); err != nil {
				return err
			}
			if err := f.issued(ctx, h.id, candidate); err != nil {
				return err
			}
		case "ready":
			if node == nil || !ready(*node) {
				if !r.ReadySince.IsZero() {
					if err := f.update(ctx, func(m map[string]fallbackRecord) error {
						v := m[key]
						v.ReadySince = time.Time{}
						m[key] = v
						return nil
					}); err != nil {
						return err
					}
				}
			} else if r.ReadySince.IsZero() {
				if err := f.update(ctx, func(m map[string]fallbackRecord) error { v := m[key]; v.ReadySince = f.now(); m[key] = v; return nil }); err != nil {
					return err
				}
			}
		case "retiring":
			current := r
			seen := map[string]bool{}
			for current.Phase == "retiring" && current.Replacement != "" {
				if seen[current.Device] {
					return fmt.Errorf("fallback replacement cycle")
				}
				seen[current.Device] = true
				var found bool
				current, found = f.snapshot()[recordKey(h.id, current.Replacement)]
				if !found {
					break
				}
			}
			if current.Phase != "ready" || current.ReadySince.IsZero() || f.now().Sub(current.ReadySince) < f.options.ReadyDuration {
				continue
			}
			replacement, err := matchingNode(h, current.Device, nodes)
			if err != nil {
				return err
			}
			if replacement == nil || !readyStable(*replacement, current.ReadySince, f.now(), f.options.ReadyDuration) {
				continue
			}
			if node == nil && !f.options.AllowUnregisteredPowerOff {
				on, err := f.powerState.GetDevicePoEState(ctx, r.Device)
				if err != nil {
					return err
				}
				if !on {
					if err := f.quarantine(ctx, key); err != nil {
						return err
					}
					continue
				}
				log.Warn().Str("device", r.Device).Msg("unregistered device requires manual shutdown or external fencing")
				continue
			}
			// Check the journal's resource version before any drain or power-off.
			if err := f.update(ctx, func(m map[string]fallbackRecord) error {
				v, ok := m[key]
				if !ok || v.Phase != "retiring" {
					return fmt.Errorf("retirement state changed")
				}
				v.ShutdownIntent = true
				m[key] = v
				return nil
			}); err != nil {
				return err
			}
			if node != nil {
				if node.UID == "" {
					return fmt.Errorf("node %s has no UID", node.Name)
				}
				ok, err := h.nodeCleaner.Drain(ctx, node.Name)
				if err != nil {
					return err
				}
				if !ok {
					return fmt.Errorf("could not drain %s", node.Name)
				}
				fresh, err := f.nodeObjects(ctx)
				if err != nil {
					return err
				}
				drained, err := matchingNode(h, r.Device, fresh)
				if err != nil {
					return err
				}
				if drained == nil || drained.UID != node.UID || !drained.Spec.Unschedulable {
					return fmt.Errorf("drained node %s changed or is not cordoned", node.Name)
				}
				replacement, err = matchingNode(h, current.Device, fresh)
				if err != nil {
					return err
				}
				if replacement == nil || !readyStable(*replacement, current.ReadySince, f.now(), f.options.ReadyDuration) {
					return fmt.Errorf("replacement no longer stably ready")
				}
			}
			if node == nil {
				fresh, err := f.nodeObjects(ctx)
				if err != nil {
					return err
				}
				late, err := matchingNode(h, r.Device, fresh)
				if err != nil {
					return err
				}
				if late != nil {
					return fmt.Errorf("device %s registered during retirement; retry with drain", r.Device)
				}
				replacement, err = matchingNode(h, current.Device, fresh)
				if err != nil {
					return err
				}
				if replacement == nil || !readyStable(*replacement, current.ReadySince, f.now(), f.options.ReadyDuration) {
					return fmt.Errorf("replacement no longer stably ready")
				}
			}
			// Check that this is a switch-controlled device; WOL cannot power off.
			if _, err := f.powerState.GetDevicePoEState(ctx, r.Device); err != nil {
				return err
			}
			if err := h.power.PowerOff(ctx, r.Device); err != nil {
				return err
			}
			if node != nil {
				deleter, ok := f.store.nodeLister.(interface {
					DeleteNodeWithUID(context.Context, string, types.UID) error
				})
				if !ok {
					return fmt.Errorf("safe node deletion unavailable for %s", node.Name)
				}
				if err := deleter.DeleteNodeWithUID(ctx, node.Name, node.UID); err != nil && !apierrors.IsNotFound(err) {
					return fmt.Errorf("delete drained node %s: %w", node.Name, err)
				}
			}
			if err := f.quarantine(ctx, key); err != nil {
				return err
			}
			log.Warn().Str("group", h.id).Str("device", r.Device).Msg("failed device powered off and quarantined")
		}
	}
	return nil
}
