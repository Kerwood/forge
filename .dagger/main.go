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
	"regexp"
	"strings"
	"time"
)

const (
	imageRepo = "ghcr.io/kerwood/forge"
	// The user Forge runs as. Numeric in the image, so Kubernetes can check
	// runAsNonRoot.
	runtimeUID = "65532"
	// The variable a release build sets to its version.
	versionVar = "github.com/kerwood/forge/internal/version.Version"
)

// A release tag: v and a version.
var releaseTagRe = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// The Tailwind version in the Justfile, which just css builds with.
var tailwindVersionRe = regexp.MustCompile(`(?m)^tailwind_version := "(v[0-9.]+)"`)

type Forge struct{}

// Compiles the static Forge binary. Returns *dagger.File.
func (m *Forge) Binary(
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
	// The version Forge shows, like 1.2.3. Empty is development.
	// +optional
	version string,
) *dagger.File {
	ldflags := "-s -w"
	if version != "" {
		ldflags += " -X " + versionVar + "=" + version
	}
	return dag.Go().BuildBinary(source, dagger.GoBuildBinaryOpts{
		Ldflags: ldflags,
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
	// The version Forge shows, like 1.2.3. Empty is development.
	// +optional
	version string,
) *dagger.Container {
	base := dag.Container().
		From("alpine:latest").
		WithExec([]string{"apk", "add", "--no-cache", "ca-certificates"}).
		WithExec([]string{"adduser", "-D", "-H", "-h", "/", "-s", "/sbin/nologin", "-u", runtimeUID, "forge"})

	return dag.Container().
		WithLabel("org.opencontainers.image.source", "https://github.com/kerwood/forge").
		WithLabel("org.opencontainers.image.created", time.Now().UTC().Format(time.RFC3339)).
		WithRootfs(dag.Directory()).
		WithFile("/forge", m.Binary(source, version)).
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

// Checks that the Go code is formatted with gofmt -s.
func (m *Forge) Fmt(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
) error {
	return dag.Go().Fmt(ctx, source)
}

// Checks that go.mod and go.sum are tidy.
func (m *Forge) ModTidy(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
) error {
	return dag.Go().ModTidy(ctx, source)
}

// Checks for known vulnerabilities in code Forge calls.
func (m *Forge) Govulncheck(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
) error {
	return dag.Go().Govulncheck(ctx, source)
}

// Runs golangci-lint.
func (m *Forge) Lint(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
) error {
	return dag.Go().Lint(ctx, source)
}

// Checks that the committed *_templ.go files match the .templ files, since
// the image is built from the committed ones.
func (m *Forge) CheckTempl(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
) error {
	_, err := dag.Container().
		From("golang:1").
		WithMountedCache("/go/pkg/mod", dag.CacheVolume("go-mod")).
		WithEnvVariable("GOMODCACHE", "/go/pkg/mod").
		WithMountedCache("/go/build-cache", dag.CacheVolume("go-build")).
		WithEnvVariable("GOCACHE", "/go/build-cache").
		WithDirectory("/src", source).
		WithWorkdir("/src").
		WithExec([]string{"sh", "-c", `
cp -r . /before
go tool templ generate >/dev/null
diff -r -q --exclude='*.templ' /before . || { echo 'the *_templ.go files are out of date: run just generate'; exit 1; }`}).
		Sync(ctx)
	return err
}

// Checks that the committed app.css matches the classes in the templates,
// built with the Tailwind version in the Justfile, since the image embeds the
// committed one.
func (m *Forge) CheckCss(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
) error {
	justfile, err := source.File("Justfile").Contents(ctx)
	if err != nil {
		return err
	}
	version := tailwindVersionRe.FindStringSubmatch(justfile)
	if version == nil {
		return fmt.Errorf("no tailwind_version in the Justfile")
	}
	base := "https://github.com/tailwindlabs/tailwindcss/releases/download/" + version[1]
	_, err = dag.Container().
		From("debian:stable-slim").
		WithFile("/usr/local/bin/tailwindcss", dag.HTTP(base+"/tailwindcss-linux-x64"), dagger.ContainerWithFileOpts{Permissions: 0o755}).
		WithFile("/sha256sums.txt", dag.HTTP(base+"/sha256sums.txt")).
		WithExec([]string{"sh", "-c", `grep 'tailwindcss-linux-x64$' /sha256sums.txt | awk '{print $1"  /usr/local/bin/tailwindcss"}' | sha256sum -c -`}).
		WithDirectory("/src", source).
		WithWorkdir("/src").
		WithExec([]string{"tailwindcss", "-i", "assets/css/globals.css", "-o", "/app.css", "--minify"}).
		WithExec([]string{"sh", "-c", `cmp -s /app.css internal/web/static/app.css || { echo 'internal/web/static/app.css is out of date: run just css'; exit 1; }`}).
		Sync(ctx)
	return err
}

// Lints the Helm chart, and renders it with config.example.yaml as its
// values, like just chart.
func (m *Forge) LintChart(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=["*", "!chart", "!config.example.yaml"]
	source *dagger.Directory,
) error {
	_, err := dag.Container().
		From("alpine/helm:4.3.3").
		WithDirectory("/src", source).
		WithWorkdir("/src").
		WithExec([]string{"helm", "lint", "chart", "-f", "config.example.yaml"}).
		WithExec([]string{"sh", "-c", "helm template forge chart -f config.example.yaml > /dev/null"}).
		Sync(ctx)
	return err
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
	image := m.Image(source, "").WithRegistryAuth("ghcr.io", ghUser, ghAuthToken)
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

// Releases the version of tag, like v1.2.3: pushes the image as 1.2.3 and
// latest, then creates the GitHub release for the tag, unless it is released
// already. The image is pushed first, so a failed push leaves no release
// behind.
// Set appVersion in chart/Chart.yaml to the version afterwards, to release a
// chart that pulls it. Returns what was done.
func (m *Forge) Release(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml"]
	source *dagger.Directory,
	// The tag to release, like v1.2.3.
	tag string,
	// The GitHub user to push the image as.
	ghUser string,
	// A token that may write packages and contents.
	ghAuthToken *dagger.Secret,
) (string, error) {
	if !releaseTagRe.MatchString(tag) {
		return "", fmt.Errorf("%q is not a version tag like v1.2.3", tag)
	}
	version := strings.TrimPrefix(tag, "v")
	github := dag.Github().WithToken(ghAuthToken).WithRepo("forge")
	if err := github.ReleaseExists(ctx, tag); err != nil {
		return "", err
	}

	image := m.Image(source, version).
		WithLabel("org.opencontainers.image.version", version).
		WithRegistryAuth("ghcr.io", ghUser, ghAuthToken)
	var refs []string
	for _, t := range []string{version, "latest"} {
		ref, err := image.Publish(ctx, imageRepo+":"+t)
		if err != nil {
			return "", err
		}
		refs = append(refs, ref)
	}
	url, err := github.CreateRelease(ctx, "Forge", tag)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Released %s\n%s", url, strings.Join(refs, "\n")), nil
}
