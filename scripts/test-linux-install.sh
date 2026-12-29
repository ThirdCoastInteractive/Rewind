#!/bin/bash
# Real Linux shell and Docker. Requires only locally available test images.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
arch=${1:-amd64}
case "$arch" in amd64|arm64) ;; *) exit 2 ;; esac
web=${2:-rewind-isolated-install:web-multi}
worker=${3:-rewind-isolated-install:ml-multi}
db=${4:-rewind-isolated-install:pg-multi}
for image in "$web" "$worker" "$db"; do
  [[ "$image" =~ ^[A-Za-z0-9_./:-]+$ ]]
  docker image inspect "$image" --format '{{.ID}}' >/dev/null
done
unset ML_IMAGE_SUFFIX COMPOSE_FILE DATABASE_DSN POSTGRES_USER POSTGRES_PASSWORD POSTGRES_DB SESSION_SECRET ENCRYPTION_KEY BASE_URL WEBSERVER_PORT REWIND_BIND_ADDRESS
project=rewind-test-$(od -An -tx1 -N12 /dev/urandom | tr -d '[:space:]')
export COMPOSE_PROJECT_NAME=$project REWIND_NO_BROWSER=1 DOCKER_DEFAULT_PLATFORM="linux/$arch"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/$project.XXXXXXXX")
fixture="$tmp/Rewind Setup"
cleanup() {
  if [[ -f "$fixture/.env" && "$PWD" == "$fixture" && "$COMPOSE_PROJECT_NAME" == "$project" ]]; then
    docker compose -p "$project" down --volumes --timeout 8
  fi
  [[ "$tmp" == /*/"$project".???????? ]] && rm -rf -- "$tmp"
}
trap cleanup EXIT
zip -q "$tmp/Rewind.zip" .env.example docker-compose.yml hwaccel.ml.yml scripts/start-rewind.sh
mkdir "$fixture"
cd "$fixture"
unzip -q "$tmp/Rewind.zip"
export REWIND_ARCHIVE_HOST_PATH="$fixture/bin/download"
cat > docker-compose.override.yml <<EOF
services:
  postgres:
    image: $db
    pull_policy: never
    platform: linux/$arch
    volumes: !override
      - fixture-db:/var/lib/postgresql/data
  rewind:
    image: $web
    pull_policy: never
    platform: linux/$arch
    networks: [rewind-network, fixture-browser]
    environment:
      YTDLP_PINNED: "1"
    ports: !override
      - "127.0.0.1:\${WEBSERVER_PORT}:8080"
  rewind-ml:
    image: $worker
    pull_policy: never
    platform: linux/$arch
  vision-model-storage:
    image: $worker
    pull_policy: never
    platform: linux/$arch
volumes:
  fixture-db:
networks:
  rewind-network:
    internal: true
  fixture-browser:
    driver: bridge
    driver_opts:
      com.docker.network.bridge.enable_ip_masquerade: "false"
EOF
start() {
  output=$(bash scripts/start-rewind.sh "${1:-start}")
  [[ "$output" == *'Setup code: '* && "$output" == *'Open Rewind at http://localhost:'* ]]
}
query() {
  docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U rewind -d rewind -Atc "$1"
}
start
docker compose exec -T rewind sh -ec 'test -w /downloads && test -w /exports && test -w /spool && test -w /fonts'
docker compose exec -T rewind-ml sh -ec 'test -w /runtime && test -w /runtime/audio_events && test -w /models/whisper'
cp .env original
query 'CREATE TABLE fixture_preserved(id int PRIMARY KEY); INSERT INTO fixture_preserved VALUES(41);' >/dev/null
bash scripts/start-rewind.sh stop
start
start update
cmp .env original
[[ $(query 'SELECT id FROM fixture_preserved') == 41 ]]
echo "Linux ZIP launcher, restart and update checks passed for linux/$arch."
