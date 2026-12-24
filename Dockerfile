FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
ARG TARGETOS TARGETARCH VERSION=dev
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X github.com/AzizJabri/uptimeguard-agent/internal/version.Version=$VERSION" -o /out/uptimeguard-agent ./cmd/uptimeguard-agent \
    && mkdir -p /out/state

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/uptimeguard-agent /usr/local/bin/uptimeguard-agent
COPY --from=build --chown=65532:65532 --chmod=700 /out/state /var/lib/uptimeguard-agent
# Machine health needs the file system of the host: -v /:/host:ro
ENV UPTIMEGUARD_HOST_ROOT=/host PATH=/usr/local/bin
USER 65532:65532
VOLUME /var/lib/uptimeguard-agent
ENTRYPOINT ["uptimeguard-agent"]
CMD ["run"]
