#!/bin/sh
# Runs before nginx starts (the official nginx image executes *.sh in
# /docker-entrypoint.d/). Renders the templated nginx config with the
# backend address from the environment:
#   BACKEND_HOST  (default: magnetbox — the compose service name)
#   BACKEND_PORT  (default: 18090)
set -e
BACKEND_HOST="${BACKEND_HOST:-magnetbox}"
BACKEND_PORT="${BACKEND_PORT:-18090}"
envsubst '${BACKEND_HOST} ${BACKEND_PORT}' \
    < /etc/nginx/nginx.conf.template \
    > /etc/nginx/nginx.conf
