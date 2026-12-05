FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The generated *_templ.go files are committed, so templ isn't needed here.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /capi-console .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /capi-console /capi-console
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/capi-console"]
