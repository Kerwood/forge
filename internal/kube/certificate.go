package kube

import (
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// The default Gateway's certificate, from cert-manager's Certificate of the
// same name in the Gateway's namespace, see the capi-gateway chart.

var certificateGVR = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}

type CertState string

const (
	// CertPending is before the first certificate: cert-manager isn't there
	// yet, or the DNS-01 challenge is running.
	CertPending CertState = "pending"
	CertIssued  CertState = "issued"
	// CertFailed is a failed try. cert-manager tries again later by itself.
	CertFailed CertState = "failed"
)

// CertView is the state of the default Gateway's certificate.
type CertView struct {
	State CertState
	// NotAfter is when the issued certificate expires.
	NotAfter time.Time
	// Message is cert-manager's explanation of the state.
	Message string
}

// certView reads a cert-manager Certificate. Ready means a valid
// certificate, also while its renewal runs. A failed try leaves
// lastFailureTime until the next one succeeds.
func certView(u *unstructured.Unstructured) CertView {
	ready, readyMsg := conditionMessage(u, "Ready")
	issuing, issuingMsg := conditionMessage(u, "Issuing")
	v := CertView{State: CertPending, Message: readyMsg}
	switch {
	case ready == "True":
		v.State = CertIssued
		if t, err := time.Parse(time.RFC3339, str(u, "status", "notAfter")); err == nil {
			v.NotAfter = t
		}
	case str(u, "status", "lastFailureTime") != "" && issuing != "True":
		v.State = CertFailed
		if issuingMsg != "" {
			v.Message = issuingMsg
		}
	case issuingMsg != "":
		v.Message = issuingMsg
	}
	return v
}

// conditionMessage returns the status and message of a condition.
func conditionMessage(u *unstructured.Unstructured, condType string) (status, message string) {
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == condType {
			status, _ = m["status"].(string)
			message, _ = m["message"].(string)
			return status, message
		}
	}
	return "", ""
}
