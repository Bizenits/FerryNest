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
EXPOSE 8080/tcp 8443/tcp 22067/tcp 3478/udp 3479/udp
HEALTHCHECK --interval=30s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/api/v1/hub/info >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/ferrynest-hub"]
