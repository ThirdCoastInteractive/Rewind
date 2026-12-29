#!/bin/bash
# Linux launcher for the extracted Rewind release.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
root=$PWD
die() { echo "Rewind Setup: $*" >&2; exit 1; }
ask() {
  answer=''
  if [[ -t 0 && "$interactive" == yes ]]; then
    read -r -p "$1 [$2] " answer || exit 1
  fi
  answer=${answer:-$2}
}
action=${1:-}
interactive=yes
[[ -z "$action" ]] || interactive=no
[[ -f docker-compose.yml && -f .env.example ]] || die "Extract the entire Rewind ZIP, including hidden files."
command -v docker >/dev/null || die "Install and open Docker Desktop, then run this launcher again."
docker compose version </dev/null >/dev/null || die "Update Docker Desktop to a version that includes Compose."
echo 'Checking Docker Desktop. Open it now if it is closed.'
for i in {1..40}; do
  engine=$(docker info --format '{{.OSType}}/{{.Architecture}}' </dev/null 2>/dev/null || true)
  [[ -z "$engine" ]] || break
  sleep 3
done
case "$engine" in
  linux/x86_64|linux/amd64|linux/aarch64|linux/arm64) echo "Docker is ready ($engine)." ;;
  '') die "Open Docker Desktop, complete any prompts, then try again." ;;
  *) die "Rewind needs a Linux Docker engine for Intel/AMD 64-bit or ARM64." ;;
esac
if [[ ! -f .env ]]; then
  [[ ! -e bin/dev/postgres/data/PG_VERSION ]] || die "Existing database found. Put the original .env back before starting."
  [[ -z "$action" || "$action" == start ]] || die 'Start Rewind once to choose the recording folder.'
  echo 'Welcome to Rewind. Press Return to accept a suggestion.'
  ask 'Where would you like to keep recordings? Enter an absolute path.' "$root/bin/download"
  folder=$answer
  [[ "$folder" = /* && "$folder" != *"'"* && "$folder" != *'$'* && "$folder" != *$'\n'* ]] || die "Use an absolute folder name without quotes, dollar signs or line breaks."
  mkdir -p "$folder" || die 'Cannot create that folder. Choose a writable location.'
  probe=$(mktemp "$folder/.rewind-check.XXXXXXXX") || die 'Cannot write to your recordings folder.'
  rm -f "$probe"
  free=$(df -Pk "$folder" | awk 'END {print int($4/1048576)}')
  [[ "$free" -gt 0 ]] || die "Make at least 1 GB available for recordings."
  echo "$free GB available for recordings. Docker and models also need free space."
  suggested=$((free/2))
  (( suggested > 0 )) || suggested=1
  (( suggested <= 250 )) || suggested=250
  ask 'How many GB may recordings, active downloads and exports use? Files are never deleted to meet the limit.' "$suggested"
  [[ "$answer" =~ ^[1-9][0-9]{0,7}$ && "$answer" -le "$free" ]] || die 'Choose a smaller amount or another disk.'
  budget=$answer
  ask 'Would you like help setting up transcription? (yes/no)' yes
  case "$answer" in [Nn]*) preset=Lightweight ;; *) preset=Recommended ;; esac
  ask 'Would you like to connect an AI assistant? (yes/no)' no
  case "$answer" in [Yy]*) assistant=true ;; *) assistant=false ;; esac
  mkdir -p bin/{spool,fonts,exports,runtime,model-catalog,model-secrets} bin/models/{whisper,ollama,gguf,vision,textcls,diarize,audio_events,imagegen}
  port=''
  for p in 8080 8088 8181 8282 8383 8484; do
    if ! (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then port=$p; break; fi
  done
  [[ -n "$port" ]] || die 'Close other local web apps and try again.'
  tmp=$(mktemp ./.env.rewind-XXXXXXXX)
  trap 'rm -f "$tmp"' EXIT
  while IFS= read -r line || [[ -n "$line" ]]; do
    line=${line%$'\r'}
    key=${line%%=*}
    case "$key" in
      POSTGRES_PASSWORD|SESSION_SECRET|ENCRYPTION_KEY|VISION_TOKEN|DIARIZE_TOKEN|AUDIO_EVENTS_TOKEN)
        secret=$(od -An -N32 -tx1 /dev/urandom | tr -d '[:space:]')
        [[ "${#secret}" = 64 ]] || die 'Could not generate private settings. Restart the launcher.'
        line="$key=$secret" ;;
      WEBSERVER_PORT) line="WEBSERVER_PORT=$port" ;;
    esac
    printf '%s\n' "$line"
  done < .env.example > "$tmp"
  printf "REWIND_ARCHIVE_HOST_PATH='%s'\nREWIND_ARCHIVE_CREATE_HOST_PATH=false\nREWIND_STORAGE_TARGET_GB=%s\n" "$folder" "$budget" >> "$tmp"
  printf 'REWIND_SETUP_PRESET=%s\nREWIND_SETUP_AGENT=%s\n' "$preset" "$assistant" >> "$tmp"
  # Match the numeric owner of Linux bind mounts for non-default users.
  if [[ "$(uname -s)" == Linux && "$(id -u)" != 0 && "$(id -u):$(id -g)" != 1000:1000 ]]; then
    printf 'REWIND_LINUX_USER=%s:%s\n' "$(id -u)" "$(id -g)" >> "$tmp"
  fi
  docker compose --env-file "$tmp" config --quiet || die 'Incomplete settings. Extract a fresh copy of Rewind.'
  ln "$tmp" .env || die 'Settings were already created. Restart the launcher.'
  [[ "$preset" != Recommended ]] || echo 'After signing in, open Setup to choose a transcription model.'
  [[ "$assistant" != true ]] || echo 'To connect an agent after signing in, open Settings > Connections.'
  action=start
fi
if [[ -z "$action" ]]; then
  echo '1 Start   2 Stop   3 Check updates   4 Update   5 Diagnose   6 Media limit   7 Acceleration'
  ask 'What would you like to do?' 1
  action=$answer
fi
if [[ "$action" == 7 ]]; then
  echo 'Finish active work first. NVIDIA uses a larger download. CPU works without a GPU.'
  ask 'Choose gpu for NVIDIA or cpu to return to standard processing. Press Return to cancel.' cancel
  case "$answer" in gpu|cpu) action=$answer ;; *) exit ;; esac
fi
gpu=no
gpu_marker="$root/bin/enable-cuda"
if [[ "$action" == gpu || "$action" == cpu ]]; then
  [[ -z "${ML_IMAGE_SUFFIX:-}" ]] && ! grep -Eq '^(COMPOSE_FILE|ML_IMAGE_SUFFIX)=.+' .env || die 'Use your existing Docker configuration to change acceleration.'
fi
if [[ "$action" == cpu ]]; then
  rm -f "$gpu_marker"
  action=start
fi
if [[ "$action" == gpu ]]; then
  [[ "$engine" == linux/x86_64 || "$engine" == linux/amd64 ]] || die 'NVIDIA requires an x64 engine. Use CPU on this computer.'
  echo 'Checking NVIDIA access inside Docker before downloading the CUDA image...'
  cid=$(docker compose ps -aq rewind-ml)
  [[ -n "$cid" ]] || die 'Start Rewind once before enabling acceleration.'
  image=$(docker inspect --format '{{.Image}}' "$cid")
  docker run --rm --pull never --network none --gpus all --entrypoint nvidia-smi "$image" --query-gpu=name --format=csv,noheader || die 'No NVIDIA GPU is available to Docker. Choose Start to continue on CPU.'
fi
if [[ -f "$gpu_marker" || "$action" == gpu ]]; then
  gpu=yes
  export ML_IMAGE_SUFFIX=-cuda
  if [[ "$action" == gpu ]]; then
    docker compose config --quiet || die 'Extract the full installation, including hwaccel.ml.yml.'
    echo 'Starting NVIDIA processing. Test the model in Settings before using it.'
    action=start
  fi
fi
dc() { docker compose "$@"; }
wait_for_web() {
  local binding
  binding=$(dc port rewind 8080) || return 1
  address="http://localhost:${binding##*:}"
  for i in {1..150}; do
    if curl -fsS --max-time 3 "$address/healthz" >/dev/null 2>&1; then return 0; fi
    sleep 2
  done
  return 1
}
case "$action" in
  1|start) ;;
  2|stop) dc stop; exit ;;
  3|check)
    dc config --images | sort -u | while IFS= read -r image; do
      remote=$(docker buildx imagetools inspect "$image" | awk '/^Digest:/ {print $2}')
      [[ -n "$remote" ]] || die "Unable to check $image. Check your connection."
      if docker image inspect --format '{{join .RepoDigests " "}}' "$image" 2>/dev/null | grep -Fq "$remote"; then
        echo "Current: $image"
      else
        echo "Update available or image missing: $image"
      fi
    done
    exit ;;
  4|update) dc pull || die 'Could not download the update. Check your connection and disk space.' ;;
  5|diagnose)
    dc config --quiet
    dc ps -a
    docker info --format 'CPU count {{.NCPU}}. Docker memory {{.MemTotal}} bytes.'
    df -h .
    dc exec -T postgres pg_isready
    exit ;;
  6|limit)
    current=$(sed -nE 's/^REWIND_STORAGE_TARGET_GB=([0-9]+).*/\1/p' .env)
    echo "Current media limit: ${current:-0} GB. Zero means no limit. Finish active work before restarting."
    if [[ -n "${2:-}" ]]; then answer=$2; else ask 'New limit in GB (0 removes the limit)' "${current:-0}"; fi
    [[ "$answer" =~ ^(0|[1-9][0-9]{0,7})$ ]] || die 'Enter a whole number of GB.'
    tmp=$(mktemp ./.env.rewind-XXXXXXXX)
    trap 'rm -f "$tmp"' EXIT
    if grep -q '^REWIND_STORAGE_TARGET_GB=' .env; then
      sed "s/^REWIND_STORAGE_TARGET_GB=.*/REWIND_STORAGE_TARGET_GB=$answer/" .env > "$tmp"
    else
      cat .env > "$tmp"
      printf '\nREWIND_STORAGE_TARGET_GB=%s\n' "$answer" >> "$tmp"
    fi
    dc --env-file "$tmp" config --quiet || die 'Could not validate the change. Settings were preserved.'
    mv "$tmp" .env
    echo 'Rewind will apply the change on startup. Existing recordings are kept.' ;;
  *) die 'Select an action from the menu.' ;;
esac
echo 'Starting Rewind. The first download and database setup can take several minutes.'
if ! dc up -d; then
  [[ "$gpu" == yes ]] || die 'Check Docker disk space, the network and folder sharing. Run this launcher again to resume.'
  echo 'NVIDIA startup failed. Returning to standard processing.'
  unset ML_IMAGE_SUFFIX
  dc up -d || die 'Could not restart. Check Docker Desktop and try again.'
  rm -f "$gpu_marker"
elif [[ "$gpu" == yes ]]; then
  mkdir -p "$root/bin"
  touch "$gpu_marker"
fi
wait_for_web || die 'The web service did not start. Select Diagnose and check Docker Desktop.'
page=$(curl -fsSL --max-time 12 "$address/register")
if [[ "$page" == *'name="setup_token"'* ]]; then
  token=$(dc logs --no-color rewind 2>&1 | sed -nE 's/.*REWIND SETUP TOKEN ([a-zA-Z0-9_-]+).*/\1/p' | tail -1)
  [[ -n "$token" ]] || die 'Restart the rewind service in Docker Desktop and try again to get your setup code.'
  echo 'Keep this window off stream. Paste this code into your browser.'
  echo "Setup code: $token"
  address="$address/register"
fi
echo "Open Rewind at $address"
echo 'Keep the extracted folder and leave Docker running. Start from this same folder next time.'
if [[ ${REWIND_NO_BROWSER:-0} != 1 ]] && command -v xdg-open >/dev/null; then
  xdg-open "$address" || true
fi
