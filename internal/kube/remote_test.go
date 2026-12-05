package kube

import (
	"os"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

func TestNodePeers(t *testing.T) {
	data, err := os.ReadFile("testdata/bgp/nodeconfig.yaml")
	if err != nil {
		t.Fatal(err)
	}
	u := &unstructured.Unstructured{}
	if err := yaml.Unmarshal(data, &u.Object); err != nil {
		t.Fatal(err)
	}
	peers := nodePeers(u)
	if len(peers) != 1 {
		t.Fatalf("got %d peers, want 1", len(peers))
	}
	p := peers[0]
	if p.Node != u.GetName() || p.Peer != "router" || p.PeerAddress != "10.5.30.1" ||
		p.LocalASN != 64513 || p.PeerASN != 64512 || p.State != "established" || p.Established.IsZero() {
		t.Errorf("unexpected peer %+v", p)
	}

	// Before Cilium reports the status, the peer comes from the spec without a state.
	delete(u.Object, "status")
	peers = nodePeers(u)
	if len(peers) != 1 || peers[0].State != "" || peers[0].Established != (time.Time{}) {
		t.Errorf("without status: unexpected peers %+v", peers)
	}
}
