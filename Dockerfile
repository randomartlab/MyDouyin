ARG GO_IMAGE=golang:1.27-bookworm
ARG RUNTIME_IMAGE=eclipse-temurin:21-jre-jammy

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS builder

ARG TARGETOS
ARG TARGETARCH
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG COMPANION_VERSION=""
RUN COMPANION_VERSION=${COMPANION_VERSION:-$(awk -F '"' '/"version"/ {print $4; exit}' mygo.json)} && \
	test -n "$COMPANION_VERSION" && CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
	go build -trimpath -ldflags="-s -w -X douyin/internal/companiond.Version=${COMPANION_VERSION}" -o /out/mydouyin-companion ./cmd/mydouyin-companion

FROM ${RUNTIME_IMAGE}

ARG APT_MIRROR=""

RUN if [ -n "${APT_MIRROR}" ] && [ -f /etc/apt/sources.list ]; then \
		mirror="${APT_MIRROR#http://}"; \
		mirror="${mirror#https://}"; \
		mirror="${mirror%/}"; \
		sed -i -E "s|https?://(archive|ports|security)\.ubuntu\.com|http://${mirror}|g" /etc/apt/sources.list; \
	fi \
	&& apt-get update \
	&& apt-get install -y --no-install-recommends ca-certificates curl tzdata \
	&& rm -rf /var/lib/apt/lists/* \
	&& groupadd -f -g 10001 mydouyin \
	&& useradd -u 10001 -g 10001 -d /data -s /usr/sbin/nologin -M mydouyin \
	&& mkdir -p /data \
	&& chown -R 10001:10001 /data

COPY --from=builder /out/mydouyin-companion /usr/local/bin/mydouyin-companion

# HOME=/data: a `user:` UID with no passwd entry would otherwise get HOME=/,
# and the TVBox engine caches spider jars under ~/.xiugou_tv_companion.
ENV MYDOUYIN_DATA_DIR=/data \
	HOME=/data \
	MYDOUYIN_COMPANION_PORT=43220 \
	MYDOUYIN_ADMIN_ADDR=0.0.0.0:43221 \
	TZ=Asia/Shanghai

VOLUME ["/data"]
WORKDIR /data

# Companion X25519+AES-GCM sync for Android TV
EXPOSE 43220/tcp
# LAN UDP discovery probe
EXPOSE 43219/udp
# Admin WebUI & REST API (keep LAN-only; do NOT port-forward to public WAN)
EXPOSE 43221/tcp

USER 10001:10001

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
	CMD curl -fsS http://127.0.0.1:43221/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/mydouyin-companion"]
