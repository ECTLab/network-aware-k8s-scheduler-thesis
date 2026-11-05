package rescheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	resourcehelper "k8s.io/component-helpers/resource"
	"k8s.io/klog/v2"

	"thesis.local/netaware/pkg/appgraph"
	"thesis.local/netaware/pkg/cluster"
)

const stateKey = "state.json"

// Kube wraps the Kubernetes operations used by the controller.
type Kube struct {
	CS  kubernetes.Interface
	Cfg *Config
}

func (k *Kube) ns() string { return k.Cfg.Namespace }

// Pods returns the non-terminal Pods of the application namespace.
func (k *Kube) Pods(ctx context.Context) ([]*v1.Pod, error) {
	list, err := k.CS.CoreV1().Pods(k.ns()).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]*v1.Pod, 0, len(list.Items))
	for i := range list.Items {
		p := &list.Items[i]
		if p.Status.Phase == v1.PodSucceeded || p.Status.Phase == v1.PodFailed {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// PodsByNode returns all non-terminal Pods of the cluster grouped by node
// (needed for the resource-fit check of A(p, t_k)).
func (k *Kube) PodsByNode(ctx context.Context) (map[string][]*v1.Pod, error) {
	list, err := k.CS.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := map[string][]*v1.Pod{}
	for i := range list.Items {
		p := &list.Items[i]
		if p.Spec.NodeName == "" || p.Status.Phase == v1.PodSucceeded || p.Status.Phase == v1.PodFailed {
			continue
		}
		out[p.Spec.NodeName] = append(out[p.Spec.NodeName], p)
	}
	return out, nil
}

// Nodes returns the Ready, schedulable candidate worker nodes.
func (k *Kube) Nodes(ctx context.Context) ([]*v1.Node, error) {
	sel, err := labels.Parse(k.Cfg.NodeSelector)
	if err != nil {
		return nil, fmt.Errorf("invalid node selector: %w", err)
	}
	list, err := k.CS.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: sel.String()})
	if err != nil {
		return nil, err
	}
	var out []*v1.Node
	for i := range list.Items {
		n := &list.Items[i]
		if n.Spec.Unschedulable {
			continue
		}
		ready := false
		for _, c := range n.Status.Conditions {
			if c.Type == v1.NodeReady && c.Status == v1.ConditionTrue {
				ready = true
			}
		}
		if ready {
			out = append(out, n)
		}
	}
	return out, nil
}

// Fits checks whether one extra replica of `pod` fits on `node`
// (requests, Pod count, nodeSelector and taints).
func Fits(pod *v1.Pod, node *v1.Node, podsOnNode []*v1.Pod) bool {
	for k, v := range pod.Spec.NodeSelector {
		if node.Labels[k] != v {
			return false
		}
	}
	logger := klog.Background()
	for i := range node.Spec.Taints {
		t := &node.Spec.Taints[i]
		if t.Effect != v1.TaintEffectNoSchedule && t.Effect != v1.TaintEffectNoExecute {
			continue
		}
		tolerated := false
		for j := range pod.Spec.Tolerations {
			if pod.Spec.Tolerations[j].ToleratesTaint(logger, t, false) {
				tolerated = true
				break
			}
		}
		if !tolerated {
			return false
		}
	}
	if violatesHostAntiAffinity(pod, podsOnNode) {
		return false
	}
	opts := resourcehelper.PodResourcesOptions{}
	req := resourcehelper.PodRequests(pod, opts)
	used := v1.ResourceList{}
	for _, p := range podsOnNode {
		for name, q := range resourcehelper.PodRequests(p, opts) {
			cur := used[name]
			cur.Add(q)
			used[name] = cur
		}
	}
	alloc := node.Status.Allocatable
	for _, name := range []v1.ResourceName{v1.ResourceCPU, v1.ResourceMemory} {
		a, ok := alloc[name]
		if !ok {
			continue
		}
		total := used[name]
		total.Add(req[name])
		if total.Cmp(a) > 0 {
			return false
		}
	}
	if maxPods, ok := alloc[v1.ResourcePods]; ok && int64(len(podsOnNode)+1) > maxPods.Value() {
		return false
	}
	return true
}

// violatesHostAntiAffinity checks the Pod's required anti-affinity terms
// with topology kubernetes.io/hostname against the Pods already on a node.
func violatesHostAntiAffinity(pod *v1.Pod, podsOnNode []*v1.Pod) bool {
	if pod.Spec.Affinity == nil || pod.Spec.Affinity.PodAntiAffinity == nil {
		return false
	}
	for _, term := range pod.Spec.Affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution {
		if term.TopologyKey != v1.LabelHostname {
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(term.LabelSelector)
		if err != nil {
			continue
		}
		namespaces := map[string]bool{}
		for _, ns := range term.Namespaces {
			namespaces[ns] = true
		}
		if len(namespaces) == 0 {
			namespaces[pod.Namespace] = true
		}
		for _, other := range podsOnNode {
			if other.UID != pod.UID && namespaces[other.Namespace] && sel.Matches(labels.Set(other.Labels)) {
				return true
			}
		}
	}
	return false
}

func (k *Kube) getCM(ctx context.Context, name string) (*v1.ConfigMap, error) {
	cm, err := k.CS.CoreV1().ConfigMaps(k.ns()).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return cm, err
}

func (k *Kube) putCM(ctx context.Context, name, key, value string) error {
	cm, err := k.getCM(ctx, name)
	if err != nil {
		return err
	}
	if cm == nil {
		_, err = k.CS.CoreV1().ConfigMaps(k.ns()).Create(ctx, &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: k.ns(),
				Labels: map[string]string{"app.kubernetes.io/part-of": "netaware"}},
			Data: map[string]string{key: value},
		}, metav1.CreateOptions{})
		return err
	}
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	cm.Data[key] = value
	_, err = k.CS.CoreV1().ConfigMaps(k.ns()).Update(ctx, cm, metav1.UpdateOptions{})
	return err
}

// Graph reads the application graph.
func (k *Kube) Graph(ctx context.Context) (*appgraph.Graph, error) {
	cm, err := k.getCM(ctx, k.Cfg.AppGraphConfigMap)
	if err != nil {
		return nil, err
	}
	return cluster.ParseAppGraph(cm)
}

// ReadOperation returns the active operation (nil if none).
func (k *Kube) ReadOperation(ctx context.Context) (*cluster.Operation, error) {
	cm, err := k.getCM(ctx, k.Cfg.OperationConfigMap)
	if err != nil {
		return nil, err
	}
	return cluster.ParseOperation(cm)
}

// WriteOperation stores the operation record read by the scheduler Filter.
func (k *Kube) WriteOperation(ctx context.Context, op *cluster.Operation) error {
	raw, err := json.Marshal(op)
	if err != nil {
		return err
	}
	return k.putCM(ctx, k.Cfg.OperationConfigMap, cluster.OperationKey, string(raw))
}

// ClearOperation removes the active operation record.
func (k *Kube) ClearOperation(ctx context.Context) error {
	return k.putCM(ctx, k.Cfg.OperationConfigMap, cluster.OperationKey, "{}")
}

// LoadState reads the persisted controller state.
func (k *Kube) LoadState(ctx context.Context) (*State, error) {
	cm, err := k.getCM(ctx, k.Cfg.StateConfigMap)
	if err != nil {
		return nil, err
	}
	s := NewState()
	if cm == nil || cm.Data[stateKey] == "" {
		return s, nil
	}
	if err := json.Unmarshal([]byte(cm.Data[stateKey]), s); err != nil {
		return nil, err
	}
	s.ensure()
	return s, nil
}

// SaveState persists the controller state.
func (k *Kube) SaveState(ctx context.Context, s *State) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return k.putCM(ctx, k.Cfg.StateConfigMap, stateKey, string(raw))
}

// Owner resolves the ReplicaSet and Deployment controlling a Pod.
func (k *Kube) Owner(ctx context.Context, pod *v1.Pod) (*appsv1.Deployment, *appsv1.ReplicaSet, error) {
	rsName := cluster.OwnerReplicaSet(pod)
	if rsName == "" {
		return nil, nil, fmt.Errorf("pod %s has no controlling ReplicaSet", pod.Name)
	}
	rs, err := k.CS.AppsV1().ReplicaSets(k.ns()).Get(ctx, rsName, metav1.GetOptions{})
	if err != nil {
		return nil, nil, err
	}
	for _, o := range rs.OwnerReferences {
		if o.Kind == "Deployment" && o.Controller != nil && *o.Controller {
			d, err := k.CS.AppsV1().Deployments(k.ns()).Get(ctx, o.Name, metav1.GetOptions{})
			return d, rs, err
		}
	}
	return nil, nil, fmt.Errorf("ReplicaSet %s is not owned by a Deployment", rsName)
}

// Scale changes the replica count through the scale subresource.
func (k *Kube) Scale(ctx context.Context, deployment string, replicas int32) error {
	_, err := k.CS.AppsV1().Deployments(k.ns()).UpdateScale(ctx, deployment, &autoscalingv1.Scale{
		ObjectMeta: metav1.ObjectMeta{Name: deployment, Namespace: k.ns()},
		Spec:       autoscalingv1.ScaleSpec{Replicas: replicas},
	}, metav1.UpdateOptions{})
	return err
}

// SetDeletionCost annotates a Pod with controller.kubernetes.io/pod-deletion-cost
// so that the ReplicaSet removes it first on scale-down.
func (k *Kube) SetDeletionCost(ctx context.Context, pod string, cost int) error {
	patch := fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}}}`, v1.PodDeletionCost, strconv.Itoa(cost))
	_, err := k.CS.CoreV1().Pods(k.ns()).Patch(ctx, pod, types.MergePatchType, []byte(patch), metav1.PatchOptions{})
	return err
}

// DeletePod deletes a Pod (delete-first eviction of the Marchese baseline).
func (k *Kube) DeletePod(ctx context.Context, pod string) error {
	err := k.CS.CoreV1().Pods(k.ns()).Delete(ctx, pod, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// GetPod returns a Pod or nil if it does not exist.
func (k *Kube) GetPod(ctx context.Context, name string) (*v1.Pod, error) {
	p, err := k.CS.CoreV1().Pods(k.ns()).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return p, err
}

// DeploymentPods lists the Pods selected by a Deployment.
func (k *Kube) DeploymentPods(ctx context.Context, d *appsv1.Deployment) ([]*v1.Pod, error) {
	sel, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
	if err != nil {
		return nil, err
	}
	list, err := k.CS.CoreV1().Pods(k.ns()).List(ctx, metav1.ListOptions{LabelSelector: sel.String()})
	if err != nil {
		return nil, err
	}
	out := make([]*v1.Pod, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, &list.Items[i])
	}
	return out, nil
}
