# One Dockerfile for every torus command, selected with ARG BINARY (the
# same pattern as forge's Dockerfile):
#
#   docker build --build-arg BINARY=torus-server -t torus-server .
#   docker build --build-arg BINARY=torus -t torus .
#
# The builder stage runs on the build host's platform and cross-compiles
# for the target (CGO_ENABLED=0, so no cross C toolchain), which is why a
# multi-arch buildx build needs no QEMU.
FROM --platform=$BUILDPLATFORM golang:1.27.2@sha256:820153096fda4de6ac1b7194d12e416b7dd8f4e9a33d17e0345b111b945162d8 AS builder

ARG TARGETOS TARGETARCH
ARG BINARY=torus-server
ARG VERSION=dev

WORKDIR /workspace
# go.sum is optional: the module has no dependencies yet.
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/${BINARY} ./cmd/${BINARY}/

# Static, non-root runtime: no shell, no package manager. The binary is
# /app whatever BINARY is, so manifests never depend on the command name.
FROM gcr.io/distroless/static:nonroot AS runtime
ARG BINARY=torus-server
WORKDIR /
COPY --from=builder /out/${BINARY} /app
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/app"]
