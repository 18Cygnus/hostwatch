FROM --platform=$BUILDPLATFORM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/18cygnus/hostwatch/internal/version.Version=$VERSION" -o /out/hw-linux-$TARGETARCH ./cmd/hw && \
    scripts/release-notices /out/hw-linux-$TARGETARCH >/out/THIRD_PARTY_LICENSES

FROM scratch AS bin
COPY --from=build /out/ /

FROM --platform=$BUILDPLATFORM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS files
RUN mkdir -p /state/agent /state/hub-config /state/hub-data && \
    mkdir -m 0700 /state/agent/hostwatch-agent /state/hub-config/hostwatch /state/hub-data/hostwatch

FROM scratch AS image
ARG TARGETARCH VERSION=dev REVISION
LABEL org.opencontainers.image.version=$VERSION
LABEL org.opencontainers.image.revision=$REVISION
LABEL org.opencontainers.image.source=https://github.com/18Cygnus/hostwatch
LABEL org.opencontainers.image.licenses=MIT
COPY --from=files /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=files /usr/share/doc/ca-certificates/copyright /usr/share/doc/ca-certificates/copyright
COPY LICENSE /LICENSE
COPY --from=bin /THIRD_PARTY_LICENSES /THIRD_PARTY_LICENSES
COPY --from=bin --chmod=0755 /hw-linux-$TARGETARCH /hw
USER 65532:65532
ENTRYPOINT ["/hw"]

FROM image AS agent
COPY --from=files --chown=65532:65532 /state/agent/ /var/lib/
HEALTHCHECK --start-period=30s CMD ["/hw", "agent", "status"]
CMD ["agent", "run"]

FROM image AS hub
COPY --from=files --chown=65532:65532 /state/hub-config/ /etc/
COPY --from=files --chown=65532:65532 /state/hub-data/ /var/lib/
HEALTHCHECK --start-period=20s CMD ["/hw", "healthcheck"]
CMD ["hub"]
