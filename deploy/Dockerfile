# FerryNest Hub – tiny static image
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=1.0.0
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/Bizenits/FerryNest/internal/hub.Version=${VERSION}" -o /ferrynest-hub ./cmd/ferrynest-hub

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 1000 ferrynest && mkdir /data && chown ferrynest /data
COPY --from=build /ferrynest-hub /usr/local/bin/ferrynest-hub
COPY LICENSE THIRD_PARTY_NOTICES.md /usr/share/licenses/ferrynest/
USER ferrynest
VOLUME /data
ENV FERRYNEST_DATA=/data
# web/API, discovery, relay, STUN (udp, two ports)
EXPOSE 22080/tcp 22081/tcp 22082/tcp 22083/udp 22084/udp
HEALTHCHECK --interval=30s --timeout=3s CMD eval "$(ferrynest-hub --show-ports)" && nc -z 127.0.0.1 "$WEB" || exit 1
ENTRYPOINT ["/usr/local/bin/ferrynest-hub"]
