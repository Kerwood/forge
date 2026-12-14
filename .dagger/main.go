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
)

// The version Forge is released as, the chart's appVersion.
var appVersionRe = regexp.MustCompile(`(?m)^appVersion:\s*(.+)$`)

// The Tailwind version in the Justfile, which just css builds with.
var tailwindVersionRe = regexp.MustCompile(`(?m)^tailwind_version := "(v[0-9.]+)"`)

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

// Returns the version to release: the appVersion in chart/Chart.yaml, which
// the chart pulls the image as.
func (m *Forge) Version(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=["*", "!chart/Chart.yaml"]
	source *dagger.Directory,
) (string, error) {
	chart, err := source.File("chart/Chart.yaml").Contents(ctx)
	if err != nil {
		return "", err
	}
	match := appVersionRe.FindStringSubmatch(chart)
	if match == nil {
		return "", fmt.Errorf("no appVersion in chart/Chart.yaml")
	}
	return strings.Trim(strings.TrimSpace(match[1]), `"'`), nil
}

// Releases the chart's appVersion, unless it is released already: pushes
// the image as <version>, then creates the GitHub release v<version> on
// commit. The image is pushed first, so a failed push leaves no release
// behind. Returns what was done.
func (m *Forge) Release(
	ctx context.Context,
	// +defaultPath="/"
	// +ignore=[".git", ".dagger", "chart", "bin", ".kube", ".env", "config.yaml", "config.*.yaml", "!config.example.yaml", "!chart/Chart.yaml"]
	source *dagger.Directory,
	// The commit that was built, which the release's tag is made on.
	commit string,
	// The GitHub user to push the image as.
	ghUser string,
	// A token that may write packages and contents.
	ghAuthToken *dagger.Secret,
) (string, error) {
	version, err := m.Version(ctx, source)
	if err != nil {
		return "", err
	}
	tag := "v" + version
	github := dag.Github().WithToken(ghAuthToken).WithRepo("forge")
	if err := github.ReleaseExists(ctx, tag); err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return fmt.Sprintf("%s is already released: bump appVersion in chart/Chart.yaml to release a new version", tag), nil
		}
		return "", err
	}

	ref, err := m.Image(source).
		WithLabel("org.opencontainers.image.version", version).
		WithRegistryAuth("ghcr.io", ghUser, ghAuthToken).
		Publish(ctx, imageRepo+":"+version)
	if err != nil {
		return "", err
	}
	url, err := github.CreateRelease(ctx, "Forge", tag, dagger.GithubCreateReleaseOpts{Target: commit})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Released %s\n%s", url, ref), nil
}
