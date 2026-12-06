# Xray proxy image: no credentials baked in.
# Mount your config.json as a volume: ./config.json:/etc/xray/config.json:ro
FROM alpine:latest
RUN apk add --no-cache ca-certificates tzdata
COPY xray /usr/local/bin/xray
COPY geoip.dat /etc/xray/geoip.dat
COPY geosite.dat /etc/xray/geosite.dat
ENV XRAY_LOCATION_ASSET=/etc/xray
ENTRYPOINT ["/usr/local/bin/xray","run","-c","/etc/xray/config.json"]
