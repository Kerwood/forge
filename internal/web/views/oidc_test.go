package views

import (
	"context"
	"strings"
	"testing"

	"github.com/kerwood/forge/internal/kube"
)

func TestOIDCLine(t *testing.T) {
	issuer := "https://oidc.kiwi.k8s.example.com"
	ready := kube.Addon{Installed: true, Ready: true}
	cases := []struct {
		name string
		oidc kube.OIDCView
		want string // "" is no line
	}{
		{"old cluster", kube.OIDCView{}, ""},
		{"off", kube.OIDCView{Issuer: issuer}, ""},
		{"starting", kube.OIDCView{Issuer: issuer, Enabled: true}, "OIDC starting"},
		{"on", kube.OIDCView{Issuer: issuer, Enabled: true, Public: true, Addon: ready}, "OIDC Endpoint"},
		{"stopping", kube.OIDCView{Issuer: issuer, Addon: ready}, "OIDC stopping"},
	}
	for _, tc := range cases {
		var b strings.Builder
		if err := oidcLine(&kube.ClusterView{OIDC: tc.oidc}).Render(context.Background(), &b); err != nil {
			t.Fatal(err)
		}
		got := b.String()
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	var b strings.Builder
	if err := oidcLine(&kube.ClusterView{OIDC: kube.OIDCView{Issuer: issuer, Enabled: true, Public: true, Addon: ready}}).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `href="`+issuer+`/.well-known/openid-configuration"`) || !strings.Contains(b.String(), "public through NetBird") {
		t.Errorf("the link should open the discovery document, with the issuer on hover: %s", b.String())
	}
	const badge = `title="Public through NetBird, without login"`
	if !strings.Contains(b.String(), badge) {
		t.Errorf("a public endpoint has the NetBird badge: %s", b.String())
	}
	b.Reset()
	if err := oidcLine(&kube.ClusterView{OIDC: kube.OIDCView{Issuer: issuer, Enabled: true, Addon: ready}}).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), badge) {
		t.Errorf("an endpoint on the network only has no NetBird badge: %s", b.String())
	}
}
