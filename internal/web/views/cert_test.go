package views

import (
	"strings"
	"testing"
	"time"

	"github.com/kerwood/forge/internal/kube"
)

func TestCertLine(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		cert      *kube.CertView
		text, col string
	}{
		{nil, "TLS certificate pending", "amber"},
		{&kube.CertView{State: kube.CertPending}, "TLS certificate pending", "amber"},
		{&kube.CertView{State: kube.CertIssued, NotAfter: now.AddDate(0, 3, 0)}, "TLS valid until 8\u00a0Mar\u00a02027", "emerald"},
		// Past cert-manager's renewal time: the renewal is failing.
		{&kube.CertView{State: kube.CertIssued, NotAfter: now.AddDate(0, 0, 5)}, "TLS expires 13\u00a0Dec\u00a02026", "amber"},
		{&kube.CertView{State: kube.CertFailed, Message: "Cloudflare API error"}, "TLS certificate failed, retrying", "red"},
	}
	for _, tc := range cases {
		text, color, _ := certLine(tc.cert, now)
		if text != tc.text || !strings.Contains(color, tc.col) {
			t.Errorf("%+v: got %q %q, want %q %s", tc.cert, text, color, tc.text, tc.col)
		}
	}
}
