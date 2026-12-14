# Secrets like NETBIRD_API_KEY are read from .env, which git ignores.
set dotenv-load

# The settings, which git ignores. Copy config.example.yaml to start.
config := env("FORGE_CONFIG", "config.yaml")

image := "ghcr.io/kerwood/forge:latest"
tailwind_version := "v4.3.5"
tailwind := "bin/tailwindcss"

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

test: generate
    go vet ./...
    go test ./...

image: generate
    docker build -t {{image}} .

# Lint the Helm chart in chart/, and render it with config.example.yaml as
# its values
chart:
    helm lint chart -f config.example.yaml
    helm template forge chart -f config.example.yaml > /dev/null
