FROM scratch
COPY --from=node:22-alpine /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY xray /usr/local/bin/xray
COPY config.json /etc/xray/config.json
COPY geoip.dat /etc/xray/geoip.dat
COPY geosite.dat /etc/xray/geosite.dat
ENV XRAY_LOCATION_ASSET=/etc/xray
ENTRYPOINT ["/usr/local/bin/xray","run","-c","/etc/xray/config.json"]
