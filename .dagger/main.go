// Builds, tests and publishes the Forge image.
//
// The Go build and tests come from github.com/kerwood/dagger-modules/go. The
// generated templ code and app.css are committed, so the build needs neither
// templ nor Tailwind.

package main

import (
	"context"
	"dagger/forge/internal/dagger"
	"fmt"
	"time"
)

const (
	imageRepo = "ghcr.io/kerwood/forge"
	// The user Forge runs as. Numeric in the image, so Kubernetes can check
	// runAsNonRoot.
	runtimeUID = "65532"
)

type Forge struct{}

// Compiles the static Forge binary. Returns *dagger.File.
func (m *Forge) Binary(
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
) *dagger.File {
	return dag.Go().BuildBinary(source, dagger.GoBuildBinaryOpts{
		Ldflags: "-s -w",
		BinName: "forge",
	})
}

// Builds the runtime image from scratch: only the binary, the CA
// certificates for the Kubernetes API, Image Factory, GitHub and NetBird, and
// a non-root user. Returns *dagger.Container.
func (m *Forge) Image(
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
) *dagger.Container {
	base := dag.Container().
		From("alpine:latest").
		WithExec([]string{"apk", "add", "--no-cache", "ca-certificates"}).
		WithExec([]string{"adduser", "-D", "-H", "-h", "/", "-s", "/sbin/nologin", "-u", runtimeUID, "forge"})

	return dag.Container().
		WithLabel("org.opencontainers.image.source", "https://github.com/kerwood/forge").
		WithLabel("org.opencontainers.image.created", time.Now().UTC().Format(time.RFC3339)).
		WithRootfs(dag.Directory()).
		WithFile("/forge", m.Binary(source)).
		WithFile("/etc/passwd", base.File("/etc/passwd")).
		WithFile("/etc/group", base.File("/etc/group")).
		WithFile("/etc/ssl/certs/ca-certificates.crt", base.File("/etc/ssl/certs/ca-certificates.crt")).
		WithUser(runtimeUID).
		WithExposedPort(8080).
		WithEntrypoint([]string{"/forge"})
}

// Runs the tests. They read chart/values.yaml, so the chart is included.
func (m *Forge) Test(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
) error {
	return dag.Go().Test(ctx, source)
}

// Builds the image and pushes it to ghcr.io/kerwood/forge with each tag.
// Returns the pushed references.
func (m *Forge) Publish(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
	// The tags, like latest and a version.
	tags []string,
	// The GitHub user to push as.
	ghUser string,
	// A token that may write packages.
	ghAuthToken *dagger.Secret,
) ([]string, error) {
	if len(tags) == 0 {
		return nil, fmt.Errorf("no tags to publish")
	}
	image := m.Image(source).WithRegistryAuth("ghcr.io", ghUser, ghAuthToken)
	var refs []string
	for _, tag := range tags {
		ref, err := image.Publish(ctx, imageRepo+":"+tag)
		if err != nil {
			return refs, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}
