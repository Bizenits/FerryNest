# OpenSync Hub – tiny static image
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=1.0.0
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/opensync/opensync/internal/hub.Version=${VERSION}" -o /opensync-hub ./cmd/opensync-hub

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 1000 opensync && mkdir /data && chown opensync /data
COPY --from=build /opensync-hub /usr/local/bin/opensync-hub
USER opensync
VOLUME /data
ENV OPENSYNC_DATA=/data
# web/API, discovery, relay, STUN (udp, two ports)
EXPOSE 8080/tcp 8443/tcp 22067/tcp 3478/udp 3479/udp
HEALTHCHECK --interval=30s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/api/v1/hub/info >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/opensync-hub"]
