package views

import (
	"context"
	"strings"
	"testing"

	"github.com/kerwood/forge/internal/version"
)

// The footer shows the version, and links a released one to its release.
func TestFooterVersion(t *testing.T) {
	old := version.Version
	defer func() { version.Version = old }()

	render := func(v string) string {
		t.Helper()
		version.Version = v
		var b strings.Builder
		if err := Layout("Test").Render(context.Background(), &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	got := render("0.3.0")
	for _, want := range []string{">v0.3.0</a>", `href="https://github.com/kerwood/forge/releases/tag/v0.3.0"`} {
		if !strings.Contains(got, want) {
			t.Errorf("a release should have %q in the footer", want)
		}
	}
	got = render("development")
	if !strings.Contains(got, ">development</span>") || strings.Contains(got, "/releases/tag/") {
		t.Error("a local build should show development, without a link")
	}
}
