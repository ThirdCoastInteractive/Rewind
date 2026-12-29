#!/usr/bin/env bash
# Exercise the real guard against synthetic commits; never use the dev index.
set -euo pipefail
guard="$(cd "$(dirname "$0")" && pwd)/check-release.sh"
temp_base="$(cd "${TMPDIR:-/tmp}" && pwd -P)"
fixture="$(mktemp -d "$temp_base/rewind-release.XXXXXXXX")"
fixture="$(cd "$fixture" && pwd -P)"
cleanup() {
  # Only remove the verified, isolated fixture, never a caller's checkout.
  if [[ "$fixture" == "$temp_base"/rewind-release.* ]]; then
    rm -rf -- "$fixture"
  fi
}
trap cleanup EXIT
unset GIT_INDEX_FILE GIT_DIR GIT_WORK_TREE
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
export GIT_AUTHOR_NAME=ThirdCoast GIT_AUTHOR_EMAIL=git@thirdcoast.tv
export GIT_COMMITTER_NAME=ThirdCoast GIT_COMMITTER_EMAIL=git@thirdcoast.tv
cd "$fixture"
git init -q
git config core.autocrlf false
git config core.excludesFile /dev/null
git config commit.gpgsign false
files=(rewind.Dockerfile ml.Dockerfile docker/postgres-vector.Dockerfile)
mkdir -p docker
for f in "${files[@]}"; do printf 'FROM alpine:3.21\n' > "$f"; done
git add .
commit() { git commit-tree "$(git write-tree)" -m fixture; }
checks=0
expect() {
  local expected="$1" label="$2" actual=0
  shift 2
  "$@" > "$fixture/result.log" 2>&1 || actual=$?
  if [[ "$actual" != "$expected" ]]; then
    cat "$fixture/result.log" >&2
    echo "FAIL: $label (expected $expected, got $actual)" >&2
    exit 1
  fi
  checks=$((checks + 1))
  echo "PASS: $label"
}
baseline="$(commit)"
expect 0 'public commit' bash "$guard" --commit "$baseline"
expect 0 'public worktree' bash "$guard"
expect 1 'invalid commit' bash "$guard" --commit no-such-commit
expect 2 'unknown option' bash "$guard" --unknown
bad_author="$(GIT_AUTHOR_NAME=Private commit)"
expect 1 'private author' bash "$guard" --commit "$bad_author"
bad_committer="$(GIT_COMMITTER_EMAIL=private@example.com commit)"
expect 1 'private committer' bash "$guard" --commit "$bad_committer"

for p in AGENTS.md CLAUDE.md .grok/skills/test.md .claude/settings.json .codex/skills/test.md .agents/skills/test.md scratch/stitch-demo/main.go scratch/stitch-demo/sample.mp4 cmd/web/templates/.tmp/ui-review/caption-preview-mobile.html \
  docker-compose.override.yml 'Start Rewind.command' scripts/release.sh docs/engineering/censor-timing-handoff.md cmd/repair-publish/main.go \
  scripts/repair-kick-video.py scripts/assemble-kick-repair.py scripts/finalize-kick-repair-manifest.py \
  scripts/test-assemble-kick-repair.py scripts/test_finalize_kick_repair_manifest.py; do
  mkdir -p "$(dirname "$p")"
  printf 'private\n' > "$p"
  git add -- "$p"
  expect 1 "reject $p" bash "$guard" --commit "$(commit)"
  expect 0 "strip $p" bash "$guard" --strip-index
  [[ -f "$p" ]] || { echo "FAIL: strip removed working file $p"; exit 1; }
  [[ "$(git write-tree)" == "$(git rev-parse "$baseline^{tree}")" ]] || exit 1
done

mkdir -p .agents/skills/rewind_clip
printf 'private\n' > .agents/skills/rewind_clip/SKILL.md
git add -- .agents/skills/rewind_clip/SKILL.md
expect 1 'reject skill name with underscore' bash "$guard" --commit "$(commit)"
expect 0 'strip skill name with underscore' bash "$guard" --strip-index
[[ -f .agents/skills/rewind_clip/SKILL.md ]] || { echo "FAIL: strip removed working skill file"; exit 1; }
[[ "$(git write-tree)" == "$(git rev-parse "$baseline^{tree}")" ]] || exit 1

mkdir -p .agents/skills/rewind-clip
printf 'public skill\n' > .agents/skills/rewind-clip/SKILL.md
git add -- .agents/skills/rewind-clip/SKILL.md
expect 0 'public agent skill' bash "$guard" --commit "$(commit)"
expect 0 'strip keeps public agent skill' bash "$guard" --strip-index
git ls-files --error-unmatch -- .agents/skills/rewind-clip/SKILL.md >/dev/null
skill_tree="$(git write-tree)"
printf 'private\n' > .agents/skills/rewind-clip/notes.md
git add -- .agents/skills/rewind-clip/notes.md
expect 1 'reject sibling under public skill' bash "$guard" --commit "$(commit)"
expect 0 'strip sibling under public skill' bash "$guard" --strip-index
git ls-files --error-unmatch -- .agents/skills/rewind-clip/SKILL.md >/dev/null
if git ls-files --error-unmatch -- .agents/skills/rewind-clip/notes.md >/dev/null 2>&1; then
  echo "FAIL: strip left .agents/skills/rewind-clip/notes.md" >&2
  exit 1
fi
[[ "$(git write-tree)" == "$skill_tree" ]] || { echo "FAIL: strip changed the public skill tree"; exit 1; }
[[ -f .agents/skills/rewind-clip/notes.md ]] || { echo "FAIL: strip removed working notes.md"; exit 1; }

mkdir -p .agents/skills/rewind-clip/references
printf 'public tool reference\n' > .agents/skills/rewind-clip/references/mcp-tools.md
git add -- .agents/skills/rewind-clip/references/mcp-tools.md
expect 0 'reviewed public tool reference' bash "$guard" --commit "$(commit)"
expect 0 'strip keeps reviewed public tool reference' bash "$guard" --strip-index
git ls-files --error-unmatch -- .agents/skills/rewind-clip/references/mcp-tools.md >/dev/null
references=(
  .agents/skills/rewind-clip/references/audio-review.md
  .agents/skills/rewind-clip/references/titles-and-covers.md
  .agents/skills/rewind-longform/references/episode-coverage.md
)
mkdir -p .agents/skills/rewind-longform/references
for ref in "${references[@]}"; do printf 'public reference\n' > "$ref"; done
git add -- "${references[@]}"
expect 0 'allow reviewed editing references' bash "$guard" --commit "$(commit)"
expect 0 'strip keeps editing references' bash "$guard" --strip-index
git ls-files --error-unmatch -- "${references[@]}" >/dev/null
reference_tree="$(git write-tree)"
printf 'private\n' > .agents/skills/rewind-clip/references/notes.md
git add -- .agents/skills/rewind-clip/references/notes.md
expect 1 'reject unreviewed reference sibling' bash "$guard" --commit "$(commit)"
expect 0 'strip unreviewed reference sibling' bash "$guard" --strip-index
[[ "$(git write-tree)" == "$reference_tree" ]] || { echo "FAIL: strip changed the public reference tree"; exit 1; }
[[ -f .agents/skills/rewind-clip/references/notes.md ]] || { echo "FAIL: strip removed working reference notes"; exit 1; }
git rm -r --cached -q -- .agents
[[ "$(git write-tree)" == "$(git rev-parse "$baseline^{tree}")" ]] || { echo "FAIL: public skill test left index dirty"; exit 1; }

mkdir -p vendor/example
printf 'public vendor documentation\n' > vendor/example/AGENTS.md
printf 'public example\n' > AGENTS.md.example
mkdir -p scratch/stitch-demo-example
printf 'public synthetic demo\n' > scratch/stitch-demo-example/main.go
git add vendor AGENTS.md.example scratch/stitch-demo-example
expect 0 'nested docs and similarly named public files' bash "$guard" --commit "$(commit)"
git read-tree "$baseline"

for f in "${files[@]}"; do
  printf '  from --platform=linux/amd64 example:local AS builder\n' > "$f"
  expect 1 "local base in worktree: $f" bash "$guard"
  git add "$f"
  expect 1 "local base in commit: $f" bash "$guard" --commit "$(commit)"
  printf 'FROM alpine:3.21\n' > "$f"
  git add "$f"
done
printf 'FROM rewind-runtime-ffmpeg:stable\n' > rewind.Dockerfile
expect 1 'private runtime with non-local tag' bash "$guard"
printf 'FROM alpine:3.21\n' > rewind.Dockerfile
git rm --cached -q rewind.Dockerfile
expect 1 'missing published Dockerfile' bash "$guard" --commit "$(commit)"
git add rewind.Dockerfile

# A locked index must fail visibly instead of reporting a successful strip.
printf 'private\n' > AGENTS.md
git add AGENTS.md
: > .git/index.lock
expect 1 'locked index' bash "$guard" --strip-index
rm .git/index.lock
echo "OK: $checks release guard checks passed"
