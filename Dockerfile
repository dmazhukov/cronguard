FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown

WORKDIR /workspace

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ cmd/
COPY api/ api/
COPY internal/ internal/

ENV CGO_ENABLED=0
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -trimpath \
    -ldflags "-s -w \
      -X main.version=${VERSION} \
      -X main.commit=${COMMIT} \
      -X main.buildDate=${BUILD_DATE}" \
    -o manager cmd/main.go

FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
# GHCR links the image to its repository by image.source.
LABEL org.opencontainers.image.source="https://github.com/dmazhukov/cronguard"
LABEL org.opencontainers.image.description="SLO-style observability operator for Kubernetes CronJobs"
LABEL org.opencontainers.image.licenses="Apache-2.0"
LABEL org.opencontainers.image.title="CronGuard"
LABEL org.opencontainers.image.url="https://github.com/dmazhukov/cronguard"
LABEL org.opencontainers.image.documentation="https://github.com/dmazhukov/cronguard#readme"
LABEL org.opencontainers.image.vendor="Dmitrii Zhukov"
LABEL org.opencontainers.image.version="${VERSION}"
LABEL org.opencontainers.image.revision="${COMMIT}"
LABEL org.opencontainers.image.created="${BUILD_DATE}"

WORKDIR /
COPY --from=builder /workspace/manager /manager

USER 65532:65532
EXPOSE 8080 8081
ENTRYPOINT ["/manager"]
