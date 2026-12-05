package views

import "testing"

func TestPhaseLabel(t *testing.T) {
	cases := map[string]string{
		"Pending":      "Pending (1/4)",
		"Provisioning": "Provisioning (2/4)",
		"Provisioned":  "Bootstrapping (3/4)",
		"Running":      "Running",
		"Deleting":     "Deleting",
		"":             "–",
	}
	for phase, want := range cases {
		if got := phaseLabel(phase); got != want {
			t.Errorf("phaseLabel(%q) = %q, want %q", phase, got, want)
		}
	}
}
