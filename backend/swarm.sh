#!/bin/sh
# Deploy the magnetbox backend stack (magnetbox only; xray is a separate stack).
# docker stack deploy expands ${VAR} from the process environment, so load
# the .env file first (it is NOT read automatically like docker compose does).
set -e
cd "$(dirname "$0")"

set -a
[ -f ./.env ] && . ./.env
set +a

APP_NAME="magnetbox"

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
    # give Swarm time to remove the services before re-creating them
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
