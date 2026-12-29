#!/bin/bash
# Exercise the extracted-folder experience without a real archive or browser.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/rewind-launch.XXXXXXXX")
trap '[[ "$tmp" == */rewind-launch.???????? ]] && rm -rf -- "$tmp"' EXIT
folder="$tmp/Rewind Setup"
mkdir -p "$folder/scripts" "$tmp/tools"
cp "$root/scripts/start-rewind.sh" "$folder/scripts/"
cp "$root/.env.example" "$root/docker-compose.yml" "$root/hwaccel.ml.yml" "$folder/"
cat > "$tmp/tools/docker" <<'DOCKER'
#!/bin/bash
set -eu
case "$*" in
  'info --format {{.OSType}}/{{.Architecture}}') echo "${TEST_ENGINE:-linux/aarch64}" ;;
  'compose version'|'compose --env-file '*' config --quiet') ;;
  'compose up -d')
    echo up >> commands
    if [[ "${ML_IMAGE_SUFFIX:-}" == -cuda ]]; then
      [[ -z "${TEST_CUDA_FAIL:-}" ]] || exit 1
      touch gpu-on
    else
      rm -f gpu-on
    fi
    [[ -z "${TEST_IMAGE_ERROR:-}" ]] ;;
  'compose config --quiet') ;;
  'run --rm --pull never --network none --gpus all --entrypoint nvidia-smi '*) [[ -z "${TEST_NO_GPU:-}" ]] ;;
  'compose port rewind 8080') echo "127.0.0.1:$(sed -n 's/^WEBSERVER_PORT=//p' .env)" ;;
  'compose logs --no-color rewind') echo 'REWIND SETUP TOKEN initial_test'; echo 'REWIND SETUP TOKEN current_test' ;;
  'compose stop') echo stopped ;;
  'compose ps -aq '*) echo "fixture-${4}" ;;
  'inspect --format '*) echo fixture-image ;;
  'compose pull')
    echo "${ML_IMAGE_SUFFIX:-}" > pull-suffix
    echo pull >> commands; [[ -z "${TEST_PULL_ERROR:-}" ]] ;;
  *) echo "Unexpected docker command $*" >&2; exit 2 ;;
esac
DOCKER
cat > "$tmp/tools/curl" <<'CURL'
#!/bin/bash
if [[ "$*" == */register && ! -e registered ]]; then echo '<input name="setup_token">'; fi
CURL
chmod +x "$tmp/tools/"*
cd "$folder"
unset ML_IMAGE_SUFFIX
export PATH="$tmp/tools:$PATH" REWIND_NO_BROWSER=1
if TEST_ENGINE=windows/unsupported bash scripts/start-rewind.sh start > /dev/null 2>&1; then exit 1; fi
test ! -e .env
output=$(bash scripts/start-rewind.sh start)
[[ "$output" == *'Setup code: current_test'* && "$output" == *'/register'* ]]
[[ $(grep -Ec '^[A-Z_]+=[0-9a-f]{64}$' .env) == 6 ]]
grep -q '^REWIND_BIND_ADDRESS=127.0.0.1$' .env
grep -q '^REWIND_SETUP_PRESET=Recommended$' .env
grep -q '^REWIND_SETUP_AGENT=false$' .env
cp .env saved
touch registered
if TEST_IMAGE_ERROR=1 bash scripts/start-rewind.sh start > /dev/null 2>&1; then exit 1; fi
output=$(TEST_ENGINE=linux/x86_64 bash scripts/start-rewind.sh start)
[[ "$output" != *'Setup code:'* && "$output" != *'/register'* ]]
cmp .env saved
if TEST_ENGINE=linux/x86_64 TEST_NO_GPU=1 bash scripts/start-rewind.sh gpu >/dev/null 2>&1; then exit 1; fi
test ! -f bin/enable-cuda
TEST_ENGINE=linux/x86_64 bash scripts/start-rewind.sh gpu >/dev/null
test -f bin/enable-cuda && test -f gpu-on
TEST_ENGINE=linux/x86_64 bash scripts/start-rewind.sh update >/dev/null
[[ $(cat pull-suffix) == -cuda && -f gpu-on ]]
TEST_ENGINE=linux/x86_64 bash scripts/start-rewind.sh start >/dev/null
test -f gpu-on
TEST_ENGINE=linux/x86_64 TEST_CUDA_FAIL=1 bash scripts/start-rewind.sh start >/dev/null
test ! -f bin/enable-cuda && test ! -f gpu-on
TEST_ENGINE=linux/x86_64 bash scripts/start-rewind.sh gpu >/dev/null
bash scripts/start-rewind.sh cpu >/dev/null
test ! -f bin/enable-cuda && test ! -f gpu-on
cmp .env saved
bash scripts/start-rewind.sh stop | grep -q stopped
: > commands
if TEST_PULL_ERROR=1 bash scripts/start-rewind.sh update > /dev/null 2>&1; then exit 1; fi
[[ $(cat commands) == pull && -z $(cat pull-suffix) ]]
cmp .env saved
: > commands
if TEST_IMAGE_ERROR=1 bash scripts/start-rewind.sh update > /dev/null 2>&1; then exit 1; fi
[[ $(cat commands) == $'pull\nup' ]]
cmp .env saved
: > commands
bash scripts/start-rewind.sh update >/dev/null
[[ $(cat commands) == $'pull\nup' ]]
cmp .env saved
bash scripts/start-rewind.sh limit 12 >/dev/null
grep -q '^REWIND_STORAGE_TARGET_GB=12$' .env
diff <(grep -vE '^(REWIND_STORAGE_TARGET_GB=|$)' saved) <(grep -vE '^(REWIND_STORAGE_TARGET_GB=|$)' .env)
if bash scripts/start-rewind.sh limit -1 >/dev/null 2>&1; then exit 1; fi
grep -q '^REWIND_STORAGE_TARGET_GB=12$' .env
echo 'Shell launcher checks passed.'
