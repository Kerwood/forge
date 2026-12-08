package views

import "testing"

func TestPhaseLabel(t *testing.T) {
	cases := map[string][2]string{
		"Pending":      {"Pending", "(1/4)"},
		"Provisioning": {"Provisioning", "(2/4)"},
		"Provisioned":  {"Bootstrapping", "(3/4)"},
		"Running":      {"Running", ""},
		"Deleting":     {"Deleting", ""},
		"":             {"–", ""},
	}
	for phase, want := range cases {
		name, step := phaseLabel(phase)
		if name != want[0] || step != want[1] {
			t.Errorf("phaseLabel(%q) = %q, %q, want %q, %q", phase, name, step, want[0], want[1])
		}
	}
}
