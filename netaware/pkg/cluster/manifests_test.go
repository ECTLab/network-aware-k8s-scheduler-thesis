package cluster

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/serializer/json"
	"k8s.io/client-go/kubernetes/scheme"
)

// TestManifestsDecodeStrictly decodes every manifest under deploy/ (with
// template placeholders filled) using the typed Kubernetes scheme in
// strict mode, which rejects unknown or misspelled fields.
func TestManifestsDecodeStrictly(t *testing.T) {
	root := filepath.Join("..", "..", "..", "deploy")
	fill := strings.NewReplacer(
		"${SCHEDULER}", "netaware-p95", "${WORK_MS}", "1",
		"${REPLICAS_A}", "1", "${REPLICAS_B}", "1", "${REPLICAS_C}", "2",
		"${NODE_SELECTOR_A}", "{thesis-node: worker1}", "${NODE_SELECTOR_B}", "{}", "${NODE_SELECTOR_C}", "{}",
		"${NAME}", "loadgen-test", "${RATE}", "20", "${DURATION}", "600s", "${WARMUP}", "30s",
	)
	serializer := json.NewSerializerWithOptions(json.DefaultMetaFactory, scheme.Scheme, scheme.Scheme,
		json.SerializerOptions{Yaml: true, Strict: true})
	files, _ := filepath.Glob(filepath.Join(root, "*.yaml"))
	tmpl, _ := filepath.Glob(filepath.Join(root, "app", "*.tmpl"))
	files = append(files, tmpl...)
	if len(files) < 7 {
		t.Fatalf("expected manifests, found %v", files)
	}
	count := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text := fill.Replace(string(raw))
		if strings.Contains(text, "${") {
			t.Fatalf("%s: unfilled placeholder", f)
		}
		for i, doc := range strings.Split(text, "\n---\n") {
			if strings.TrimSpace(stripComments(doc)) == "" {
				continue
			}
			if _, _, err := serializer.Decode([]byte(doc), nil, nil); err != nil {
				t.Errorf("%s document %d: %v", filepath.Base(f), i, err)
			}
			count++
		}
	}
	t.Logf("decoded %d Kubernetes objects", count)
}

func stripComments(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
