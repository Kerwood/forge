# Secrets like NETBIRD_API_KEY are read from .env, which git ignores.
set dotenv-load

# The settings, which git ignores. Copy config.example.yaml to start.
config := env("FORGE_CONFIG", "config.yaml")

image := "ghcr.io/kerwood/forge:latest"
tailwind_version := "v4.3.5"
tailwind := "bin/tailwindcss"

# List the recipes
default:
    @just --list

# Download the Tailwind CSS standalone CLI into bin/, checked against the release checksums
tools:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    base=https://github.com/tailwindlabs/tailwindcss/releases/download/{{tailwind_version}}
    curl -sSfL -o {{tailwind}} "$base/tailwindcss-linux-x64"
    curl -sSfL "$base/sha256sums.txt" | grep 'tailwindcss-linux-x64$' | awk '{print $1"  {{tailwind}}"}' | sha256sum -c -
    chmod +x {{tailwind}}

# Build the CSS from assets/css/globals.css and the classes used in the templates
css:
    {{tailwind}} -i assets/css/globals.css -o internal/web/static/app.css --minify

# Regenerate the templ code and the CSS
generate:
    go tool templ generate
    just css

# Run against the cluster in $KUBECONFIG
run: generate
    go run . -listen 127.0.0.1:8080 -config {{config}}

# Run with config.l2.yaml, which tests L2 announcements instead of BGP
run-l2:
    just config=config.l2.yaml run

# Rebuild and restart on changes to .templ and .go files, and rebuild the CSS on class changes
dev:
    #!/usr/bin/env bash
    trap 'kill 0' EXIT
    {{tailwind}} -i assets/css/globals.css -o internal/web/static/app.css --watch &
    go tool templ generate --watch --proxy="http://127.0.0.1:8080" --cmd="go run . -listen 127.0.0.1:8080 -config {{config}}"

# Add shadcn-templ components, e.g. "just add tabs"
add +components:
    go tool shadcn-templ add {{components}}
    go tool templ generate
    go mod tidy

# Regenerate, then vet and test the Go code
test: generate
    go vet ./...
    go test ./...

# Build the image with the Dockerfile
image: generate
    docker build -t {{image}} .

# Lint the Helm chart, and render it with config.example.yaml as its values
chart:
    helm lint chart -f config.example.yaml
    helm template forge chart -f config.example.yaml > /dev/null

# Zensical for the docs in docs/, run from its image, as your own user so
# docs/site and docs/.cache aren't owned by root.
zensical := "zensical/zensical:0.1.6"
zensical_run := "docker run --rm --user $(id -u):$(id -g) -v \"$PWD/docs\":/docs:z"

# Live-reloading preview of the docs on http://localhost:<port>
docs port="8000":
    {{ zensical_run }} -it -p {{ port }}:8000 {{ zensical }}

# Strict build of the docs into docs/site: warnings fail it
docs-build:
    {{ zensical_run }} {{ zensical }} build --clean --strict

# Remove the docs' build output
docs-clean:
    rm -rf docs/site docs/.cache
