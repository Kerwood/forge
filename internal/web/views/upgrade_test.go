package views

import (
	"context"
	"strings"
	"testing"

	"github.com/kerwood/forge/internal/kube"
)

func TestUpgradeButton(t *testing.T) {
	cases := []struct {
		name string
		c    kube.ClusterView
		want bool
	}{
		{"newest", kube.ClusterView{Version: "v1.37.4", CanScale: true}, false},
		{"older", kube.ClusterView{Version: "v1.36.7", CanScale: true, UpgradeTargets: []string{"v1.36.8"}}, true},
		{"upgrading to the newest", kube.ClusterView{Version: "v1.36.8", UpgradingTo: "v1.37.4"}, true},
	}
	for _, tc := range cases {
		var b strings.Builder
		if err := UpgradeAction("kiwi", &tc.c).Render(context.Background(), &b); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(b.String(), "Upgrade"); got != tc.want {
			t.Errorf("%s: button shown %v, want %v", tc.name, got, tc.want)
		}
	}
}
