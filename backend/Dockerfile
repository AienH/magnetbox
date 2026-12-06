# Prebuilt-binary image: the arm64 binaries and UI dist are built on the
# developer's machine and copied in; the server only packages, never compiles.
# Runs as root to match the original image: host-mounted dirs (data/,
# downloads/, cache/, logs/) are root-owned on the server.
FROM alpine:latest
RUN apk add --no-cache ca-certificates tzdata ffmpeg \
    && addgroup -S magnetbox && adduser -S -G magnetbox magnetbox
WORKDIR /data
COPY bin/magnetbox /usr/local/bin/magnetbox
COPY bin/mktorrent /usr/local/bin/mktorrent
# uploaded binaries may lack the exec bit - force it inside the image
RUN chmod +x /usr/local/bin/magnetbox /usr/local/bin/mktorrent
COPY internal/webui/dist /data/webui/dist
EXPOSE 18090
ENTRYPOINT ["/usr/local/bin/magnetbox"]
