# syntax=docker/dockerfile:1
# Build natively on the host arch and cross-compile: Cloudflare Containers
# run linux/amd64, and emulated builds on Apple Silicon are ~10x slower.
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/warden ./cmd/warden

# distroless/static: no shell, no package manager, runs as uid 65532.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/warden /warden
EXPOSE 8080
ENTRYPOINT ["/warden", "serve", "--addr", ":8080"]
