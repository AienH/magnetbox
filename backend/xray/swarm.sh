#!/bin/sh
# Deploy the xray proxy stack (separate from the magnetbox backend stack).
# The backend reaches it as "xray" over the shared swarm_app network.
set -e
cd "$(dirname "$0")"

APP_NAME="xray"

usage() {
    echo "Usage: sh swarm.sh [start|stop|restart|status]"
    exit 1
}

start() {
    docker stack deploy -c ./swarm.docker-compose.yml "${APP_NAME}"
}

stop() {
    docker stack rm "${APP_NAME}"
}

status() {
    docker service ls | grep "${APP_NAME}"
}

restart() {
    stop
    sleep 8
    start
}

case "$1" in
    "start")   start   ;;
    "stop")    stop    ;;
    "status")  status  ;;
    "restart") restart ;;
    *) usage ;;
esac
