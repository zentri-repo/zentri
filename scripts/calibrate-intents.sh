#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Scores intent classification on examples/intents/pairs.jsonl and prints
# precision and recall for each class (ADR-0006).
#
# It always scores the offline hash embedder. It also scores Ollama's
# nomic-embed-text when an Ollama server answers at OLLAMA_URL (default
# http://127.0.0.1:11434, the Compose `ollama` profile). With
# --ollama-container it starts a throwaway Ollama container on a random
# 127.0.0.1 port with its own volume, pulls the model, scores, and removes
# the container and the volume. That needs Docker and a network.
#
# Other arguments go to `zentri-server intents calibrate`, for example --json.
set -euo pipefail

cd "$(dirname "$0")/.."

# Keep in step with deploy/docker-compose.yml.
ollama_image=ollama/ollama:0.40.17

container=false
args=()
for a in "$@"; do
  case $a in
    --ollama-container) container=true ;;
    *) args+=("$a") ;;
  esac
done

bin=$(mktemp -d)
name=""
cleanup() {
  rm -rf "$bin"
  if [[ -n $name ]]; then
    docker rm -f "$name" >/dev/null 2>&1 || true
    docker volume rm "$name" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

go build -o "$bin/zentri-server" ./server/cmd/zentri-server

echo "=== hash embedder (offline)"
"$bin/zentri-server" intents calibrate --embedder hash ${args[@]+"${args[@]}"}

url=${OLLAMA_URL:-http://127.0.0.1:11434}
if $container; then
  name="zentri-calibrate-ollama-$$"
  docker volume create "$name" >/dev/null
  docker run -d --rm --name "$name" -v "$name:/root/.ollama" -p 127.0.0.1::11434 "$ollama_image" >/dev/null
  port=$(docker port "$name" 11434/tcp | head -n1 | sed 's/.*://')
  url="http://127.0.0.1:$port"
  for _ in $(seq 1 60); do
    curl -fsS "$url/api/version" >/dev/null 2>&1 && break
    sleep 1
  done
  docker exec "$name" ollama pull nomic-embed-text >/dev/null
fi

if version=$(curl -fsS "$url/api/version" 2>/dev/null); then
  model=${ZENTRI_EMBED_MODEL:-nomic-embed-text}
  echo
  echo "=== ollama embedder: $model, server $version"
  # The first call loads the model, so it gets a longer timeout.
  ZENTRI_EMBED_BASE_URL=$url ZENTRI_EMBED_MODEL=$model ZENTRI_MODEL_TIMEOUT=60s \
    "$bin/zentri-server" intents calibrate --embedder ollama ${args[@]+"${args[@]}"}
else
  echo
  echo "=== ollama embedder: nothing answers at $url, skipped (--ollama-container starts one)"
fi
