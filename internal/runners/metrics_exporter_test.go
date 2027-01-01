package runners

import (
	"context"
	"io"
	"testing"

	"github.com/topolvm/topolvm"
	"github.com/topolvm/topolvm/pkg/lvmd/proto"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// fakeWatchClient returns its responses and then io.EOF.
type fakeWatchClient struct {
	grpc.ClientStream
	responses []*proto.WatchResponse
}

func (c *fakeWatchClient) Recv() (*proto.WatchResponse, error) {
	if len(c.responses) == 0 {
		return nil, io.EOF
	}
	res := c.responses[0]
	c.responses = c.responses[1:]
	return res, nil
}

func TestUpdateNode(t *testing.T) {
	for name, annotations := range map[string]map[string]string{
		"no annotations":    nil,
		"other annotations": {"foo": "bar"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Annotations: annotations}}
			c := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(node).Build()
			m := &metricsExporter{client: c, nodeName: "node"}
			wc := &fakeWatchClient{responses: []*proto.WatchResponse{{
				FreeBytes: 10,
				Items:     []*proto.WatchItem{{DeviceClass: "dc", FreeBytes: 10, SizeBytes: 20}},
			}}}
			if err := m.updateNode(ctx, wc, make(chan NodeMetrics, 1)); err != nil {
				t.Fatal(err)
			}

			var got corev1.Node
			if err := c.Get(ctx, client.ObjectKeyFromObject(node), &got); err != nil {
				t.Fatal(err)
			}
			for _, dc := range []string{topolvm.DefaultDeviceClassAnnotationName, "dc"} {
				if v := got.Annotations[topolvm.GetCapacityKeyPrefix()+dc]; v != "10" {
					t.Errorf("capacity of %s: got %q, want 10", dc, v)
				}
			}
			for k, v := range annotations {
				if got.Annotations[k] != v {
					t.Errorf("annotation %s: got %q, want %q", k, got.Annotations[k], v)
				}
			}
		})
	}
}
