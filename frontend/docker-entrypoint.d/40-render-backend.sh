#!/bin/sh
# Runs before nginx starts (the official nginx image executes *.sh in
# /docker-entrypoint.d/). Renders the templated nginx config with the
# backend address from the environment:
#   BACKEND_ADDR (default: magnetbox:18090 — the compose service name:port)
set -e
BACKEND_ADDR="${BACKEND_ADDR:-magnetbox:18090}"
envsubst '${BACKEND_ADDR}' \
    < /etc/nginx/nginx.conf.template \
    > /etc/nginx/nginx.conf
