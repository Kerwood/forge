package kube

import (
	"testing"
	"time"
)

func cert(status map[string]any) map[string]any {
	return map[string]any{"metadata": map[string]any{"name": "default"}, "status": status}
}

func cond(t, status, msg string) map[string]any {
	return map[string]any{"type": t, "status": status, "message": msg}
}

func TestCertView(t *testing.T) {
	cases := map[string]struct {
		status map[string]any
		want   CertView
	}{
		"new": {
			map[string]any{},
			CertView{State: CertPending},
		},
		"issuing": {
			map[string]any{"conditions": []any{
				cond("Ready", "False", "Issuing certificate as Secret does not exist"),
				cond("Issuing", "True", "Issuing certificate as Secret does not exist"),
			}},
			CertView{State: CertPending, Message: "Issuing certificate as Secret does not exist"},
		},
		"issued": {
			map[string]any{"notAfter": "2027-03-08T16:29:24Z", "conditions": []any{
				cond("Ready", "True", "Certificate is up to date and has not expired"),
			}},
			CertView{State: CertIssued, NotAfter: time.Date(2027, 3, 8, 16, 29, 24, 0, time.UTC), Message: "Certificate is up to date and has not expired"},
		},
		// A renewal runs while the old certificate is still valid.
		"renewing": {
			map[string]any{"notAfter": "2027-03-08T16:29:24Z", "conditions": []any{
				cond("Ready", "True", "Certificate is up to date and has not expired"),
				cond("Issuing", "True", "Renewing certificate as renewal was scheduled"),
			}},
			CertView{State: CertIssued, NotAfter: time.Date(2027, 3, 8, 16, 29, 24, 0, time.UTC), Message: "Certificate is up to date and has not expired"},
		},
		"failed": {
			map[string]any{"lastFailureTime": "2026-12-08T18:00:00Z", "conditions": []any{
				cond("Ready", "False", "Issuing certificate as Secret does not exist"),
				cond("Issuing", "False", "The certificate request has failed to complete and will be retried: Cloudflare API error"),
			}},
			CertView{State: CertFailed, Message: "The certificate request has failed to complete and will be retried: Cloudflare API error"},
		},
		// cert-manager is trying again after a failure.
		"retrying": {
			map[string]any{"lastFailureTime": "2026-12-08T18:00:00Z", "conditions": []any{
				cond("Ready", "False", "Issuing certificate as Secret does not exist"),
				cond("Issuing", "True", "Issuing certificate as Secret does not exist"),
			}},
			CertView{State: CertPending, Message: "Issuing certificate as Secret does not exist"},
		},
	}
	for name, tc := range cases {
		if got := certView(obj(cert(tc.status))); got != tc.want {
			t.Errorf("%s: got %+v\nwant %+v", name, got, tc.want)
		}
	}
}
