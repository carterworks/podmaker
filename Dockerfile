# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/podmaker ./cmd/podmaker

FROM alpine:3.22
ARG TARGETARCH

RUN apk add --no-cache ca-certificates ffmpeg zlib \
    && case "${TARGETARCH:-amd64}" in \
         amd64) ytdlp=yt-dlp_musllinux ;; \
         arm64) ytdlp=yt-dlp_musllinux_aarch64 ;; \
         *) echo "unsupported architecture: ${TARGETARCH}" >&2; exit 1 ;; \
       esac \
    && wget -q -O /usr/local/bin/yt-dlp \
       "https://github.com/yt-dlp/yt-dlp/releases/latest/download/${ytdlp}" \
    && chmod 0755 /usr/local/bin/yt-dlp \
    && addgroup -S -g 10001 podmaker \
    && adduser -S -D -H -u 10001 -G podmaker podmaker \
    && mkdir -p /data \
    && chown podmaker:podmaker /data

COPY --from=build /out/podmaker /usr/local/bin/podmaker

USER podmaker
ENV PORT=8080 \
    DATA_DIR=/data \
    HOME=/tmp
EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- "http://127.0.0.1:${PORT}/healthz" >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/podmaker"]
