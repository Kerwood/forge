image := "ghcr.io/kerwood/capi-console:latest"

# Regenerate the templ code
generate:
    go tool templ generate

# Run against the cluster in $KUBECONFIG
run: generate
    go run . -listen 127.0.0.1:8080

# Rebuild and restart on changes to .templ and .go files
dev:
    go tool templ generate --watch --proxy="http://127.0.0.1:8080" --cmd="go run . -listen 127.0.0.1:8080"

test: generate
    go vet ./...
    go test ./...

image: generate
    docker build -t {{image}} .
