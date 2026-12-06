#!/bin/bash
# Deploy magnetbox stack (separated frontend/backend on Docker Swarm).
# docker compose config resolves .env substitution but adds keys that
# docker stack deploy (swarm) rejects; swarm_filter.py strips them.
APP_NAME="magnetbox"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

start() {
    docker stack deploy -c <(docker compose -f "${SCRIPT_DIR}/swarm.docker-compose.yml" config | python3 "${SCRIPT_DIR}/swarm_filter.py") ${APP_NAME}
}

stop() {
    docker stack rm ${APP_NAME}
}

status() {
    docker service ls | grep ${APP_NAME}
}

restart() {
    stop
    sleep 5
    start
}

case "$1" in
    "start")  start  ;;
    "stop")   stop   ;;
    "status") status ;;
    "restart") restart ;;
    *) echo "Usage: $0 [start|stop|restart|status]"; exit 1 ;;
esac
