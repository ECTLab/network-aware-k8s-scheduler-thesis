package rescheduler

import (
	"testing"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func testPod(name, app, cpu string, antiAffinity bool) *v1.Pod {
	p := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "thesis", UID: types.UID(name),
			Labels: map[string]string{"app": app}},
		Spec: v1.PodSpec{Containers: []v1.Container{{
			Name: "c",
			Resources: v1.ResourceRequirements{Requests: v1.ResourceList{
				v1.ResourceCPU: resource.MustParse(cpu), v1.ResourceMemory: resource.MustParse("32Mi")}},
		}}},
	}
	if antiAffinity {
		p.Spec.Affinity = &v1.Affinity{PodAntiAffinity: &v1.PodAntiAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: []v1.PodAffinityTerm{{
				TopologyKey:   v1.LabelHostname,
				LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}},
			}},
		}}
	}
	return p
}

func testNode(cpu string) *v1.Node {
	return &v1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "n", Labels: map[string]string{"thesis-worker": "true"}},
		Status: v1.NodeStatus{Allocatable: v1.ResourceList{
			v1.ResourceCPU: resource.MustParse(cpu), v1.ResourceMemory: resource.MustParse("1Gi"),
			v1.ResourcePods: resource.MustParse("110")}},
	}
}

func TestFitsResources(t *testing.T) {
	p := testPod("c-0", "service-c", "300m", false)
	if !Fits(p, testNode("1"), []*v1.Pod{testPod("x", "other", "600m", false)}) {
		t.Fatal("300m + 600m <= 1 CPU should fit")
	}
	if Fits(p, testNode("1"), []*v1.Pod{testPod("x", "other", "800m", false)}) {
		t.Fatal("300m + 800m > 1 CPU must not fit")
	}
}

func TestFitsHostAntiAffinity(t *testing.T) {
	p := testPod("c-0", "service-c", "100m", true)
	if Fits(p, testNode("4"), []*v1.Pod{testPod("c-1", "service-c", "100m", true)}) {
		t.Fatal("node already hosting a service-c replica must be excluded")
	}
	if !Fits(p, testNode("4"), []*v1.Pod{testPod("b-0", "service-b", "100m", false)}) {
		t.Fatal("node without service-c replica should fit")
	}
}

func TestFitsTaint(t *testing.T) {
	n := testNode("4")
	n.Spec.Taints = []v1.Taint{{Key: "node-role.kubernetes.io/control-plane", Effect: v1.TaintEffectNoSchedule}}
	if Fits(testPod("a", "service-a", "100m", false), n, nil) {
		t.Fatal("untolerated NoSchedule taint must exclude the node")
	}
}
