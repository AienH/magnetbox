#!/bin/sh
# Runs before nginx starts (the official nginx image executes *.sh in
# /docker-entrypoint.d/). Renders the templated nginx config with the
# backend address from the environment:
#   MAGNETBOX_API (default: magnetbox:18090 — the compose service name:port)
set -e
MAGNETBOX_API="${MAGNETBOX_API:-magnetbox:18090}"
envsubst '${MAGNETBOX_API}' \
    < /etc/nginx/nginx.conf.template \
    > /etc/nginx/nginx.conf
