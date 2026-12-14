package views

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
)

// disabledAttr is the disabled attribute, not the disabled: Tailwind classes.
var disabledAttr = regexp.MustCompile(`\sdisabled[\s>]`)

func TestDownloadButton(t *testing.T) {
	render := func(ready bool) string {
		var b strings.Builder
		if err := downloadButton("/clusters/x/kubeconfig", "kubeconfig", ready, "Not yet.").Render(context.Background(), &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	ready := render(true)
	if !strings.Contains(ready, `href="/clusters/x/kubeconfig"`) || disabledAttr.MatchString(ready) || strings.Contains(ready, "title=") {
		t.Errorf("ready button should be an enabled link without a hint:\n%s", ready)
	}

	waiting := render(false)
	if strings.Contains(waiting, "href=") || !disabledAttr.MatchString(waiting) || !strings.Contains(waiting, `title="Not yet."`) {
		t.Errorf("waiting button should be disabled, without a link, with a hint:\n%s", waiting)
	}

	// For a look in the browser: FORGE_PREVIEW=file.html go test -run TestDownloadButton
	if out := os.Getenv("FORGE_PREVIEW"); out != "" {
		if err := os.WriteFile(out, []byte(`<html class="dark"><link rel="stylesheet" href="app.css"><body class="bg-background p-8"><div class="flex gap-2">`+ready+waiting+`</div></body></html>`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
