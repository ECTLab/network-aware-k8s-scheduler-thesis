// Package cluster contains Kubernetes helpers shared by the scheduler
// plugin and the redeployment controller.
package cluster

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	v1 "k8s.io/api/core/v1"

	"thesis.local/netaware/pkg/appgraph"
	"thesis.local/netaware/pkg/netcost"
)

const (
	// AppGraphKey is the ConfigMap key holding the application graph JSON.
	AppGraphKey = "appgraph.json"
	// OperationKey is the ConfigMap key holding the active move operation.
	OperationKey = "operation.json"
)

// IsReady reports whether a Pod is Running, Ready and not terminating.
func IsReady(p *v1.Pod) bool {
	if p == nil || p.DeletionTimestamp != nil || p.Spec.NodeName == "" || p.Status.Phase != v1.PodRunning {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == v1.PodReady {
			return c.Status == v1.ConditionTrue
		}
	}
	return false
}

// ReadySince returns the time the Pod became Ready (zero if not ready).
func ReadySince(p *v1.Pod) time.Time {
	for _, c := range p.Status.Conditions {
		if c.Type == v1.PodReady && c.Status == v1.ConditionTrue {
			return c.LastTransitionTime.Time
		}
	}
	return time.Time{}
}

// ServiceOf returns the microservice name of a Pod.
func ServiceOf(p *v1.Pod, label string) string {
	if p == nil || p.Labels == nil {
		return ""
	}
	return p.Labels[label]
}

// Placements groups ready Pods by microservice: service -> node -> k_j.
// Pods listed in `exclude` (by UID) are ignored.
func Placements(pods []*v1.Pod, label string, exclude map[string]bool) map[string]netcost.Placement {
	out := map[string]netcost.Placement{}
	for _, p := range pods {
		if !IsReady(p) || exclude[string(p.UID)] {
			continue
		}
		svc := ServiceOf(p, label)
		if svc == "" {
			continue
		}
		if out[svc] == nil {
			out[svc] = netcost.Placement{}
		}
		out[svc][p.Spec.NodeName]++
	}
	return out
}

// ScheduledPods is Diktyo's scheduled list (GetScheduledList): Pods that
// have a node (Spec.NodeName set, ready or not) and are not terminating.
// Pods listed in `exclude` (by UID) are ignored.
func ScheduledPods(pods []*v1.Pod, label string, exclude map[string]bool) []netcost.ScheduledPod {
	var out []netcost.ScheduledPod
	for _, p := range pods {
		if p.Spec.NodeName == "" || p.DeletionTimestamp != nil || exclude[string(p.UID)] {
			continue
		}
		if svc := ServiceOf(p, label); svc != "" {
			out = append(out, netcost.ScheduledPod{Service: svc, Node: p.Spec.NodeName})
		}
	}
	return out
}

// ParseAppGraph reads the graph stored in a ConfigMap.
func ParseAppGraph(cm *v1.ConfigMap) (*appgraph.Graph, error) {
	if cm == nil {
		return nil, fmt.Errorf("app graph ConfigMap not found")
	}
	raw, ok := cm.Data[AppGraphKey]
	if !ok {
		return nil, fmt.Errorf("ConfigMap %s/%s has no key %q", cm.Namespace, cm.Name, AppGraphKey)
	}
	return appgraph.Parse([]byte(raw))
}

// Operation is the record of the single active make-before-break move
// (Chapter 3, "move without capacity reduction", step 1). The scheduler
// plugin reads it in Filter to pin the new replica to the target node.
type Operation struct {
	ID               string  `json:"id"`
	Chain            string  `json:"chain"`
	Service          string  `json:"service"`
	Namespace        string  `json:"namespace"`
	Deployment       string  `json:"deployment"`
	ReplicaSet       string  `json:"replicaSet"`
	OldPod           string  `json:"oldPod"`
	OldNode          string  `json:"oldNode"`
	TargetNode       string  `json:"targetNode"`
	OriginalReplicas int32   `json:"originalReplicas"`
	StartedAt        float64 `json:"startedAt"` // Unix seconds
	ExpiresAt        float64 `json:"expiresAt"` // Unix seconds
	PredictedGainMs  float64 `json:"predictedGainMs"`
	RBeforeMs        float64 `json:"rBeforeMs"`
	Phase            string  `json:"phase"`
	NewPod           string  `json:"newPod,omitempty"`
}

// ParseOperation reads the active operation; nil if none.
func ParseOperation(cm *v1.ConfigMap) (*Operation, error) {
	if cm == nil {
		return nil, nil
	}
	raw := strings.TrimSpace(cm.Data[OperationKey])
	if raw == "" || raw == "{}" || raw == "null" {
		return nil, nil
	}
	var op Operation
	if err := json.Unmarshal([]byte(raw), &op); err != nil {
		return nil, err
	}
	if op.TargetNode == "" || op.ReplicaSet == "" {
		return nil, nil
	}
	return &op, nil
}

// OwnerReplicaSet returns the name of the Pod's controlling ReplicaSet.
func OwnerReplicaSet(p *v1.Pod) string {
	for _, o := range p.OwnerReferences {
		if o.Kind == "ReplicaSet" && o.Controller != nil && *o.Controller {
			return o.Name
		}
	}
	return ""
}

// PinnedTarget returns the target node if the Pod is the new replica of
// the active operation: it belongs to the operation's ReplicaSet and was
// created after the operation started.
func PinnedTarget(op *Operation, p *v1.Pod) (string, bool) {
	if op == nil || p == nil || p.Namespace != op.Namespace {
		return "", false
	}
	if OwnerReplicaSet(p) != op.ReplicaSet {
		return "", false
	}
	if float64(p.CreationTimestamp.Unix()) < op.StartedAt-1 {
		return "", false
	}
	if op.ExpiresAt > 0 && float64(time.Now().Unix()) > op.ExpiresAt+60 {
		return "", false // stale record
	}
	return op.TargetNode, true
}
