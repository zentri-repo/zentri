#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Scores intent classification on examples/intents/pairs.jsonl and prints
# precision and recall for each class (ADR-0006).
#
# It always scores the offline hash embedder. It also scores an Ollama
# embedder, ZENTRI_EMBED_MODEL or nomic-embed-text, when an Ollama server
# answers at OLLAMA_URL (default http://127.0.0.1:11434, the Compose `ollama`
# profile). With --ollama-container it starts a throwaway Ollama container
# on a random 127.0.0.1 port with its own volume, pulls the models, scores,
# and removes the container and the volume. That needs Docker and a network.
#
# Other arguments go to `zentri-server intents calibrate`. For example:
#   --heldout examples/intents/heldout/pairs.jsonl  also score a frozen test
#             set; repeat it for heldout-v2/ and heldout-v3/
#   --judge   ask the chat model in ZENTRI_LLM_MODEL (on the same Ollama unless
#             ZENTRI_LLM_BASE_URL is set) about the closest stored tasks of
#             each check, as the coordinator does
#   --json    print the full report
# ADR-0006 lists the commands behind its tables.
set -euo pipefail

cd "$(dirname "$0")/.."

# Keep in step with deploy/docker-compose.yml.
ollama_image=ollama/ollama:0.40.19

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

url=${OLLAMA_URL:-http://127.0.0.1:11434}
if $container; then
  name="zentri-calibrate-ollama-$$"
  docker volume create "$name" >/dev/null
  # The same runner settings as the Compose service.
  docker run -d --rm --name "$name" -v "$name:/root/.ollama" -p 127.0.0.1::11434 \
    -e LLAMA_ARG_THREADS="${OLLAMA_THREADS:-4}" -e OLLAMA_KEEP_ALIVE=-1 "$ollama_image" >/dev/null
  port=$(docker port "$name" 11434/tcp | head -n1 | sed 's/.*://')
  url="http://127.0.0.1:$port"
  for _ in $(seq 1 60); do
    curl -fsS "$url/api/version" >/dev/null 2>&1 && break
    sleep 1
  done
  docker exec "$name" ollama pull "${ZENTRI_EMBED_MODEL:-nomic-embed-text}" >/dev/null
  if [[ -n ${ZENTRI_LLM_MODEL:-} && -z ${ZENTRI_LLM_BASE_URL:-} ]]; then
    docker exec "$name" ollama pull "$ZENTRI_LLM_MODEL" >/dev/null
  fi
fi

# A chat model named without a URL is served by the same Ollama. The first
# call loads a model, so model calls get 60 s unless ZENTRI_MODEL_TIMEOUT is
# set. Each check's calls still share the coordinator's 25 s model budget.
# Latency and judge failures at the coordinator's default need it set.
export ZENTRI_MODEL_TIMEOUT=${ZENTRI_MODEL_TIMEOUT:-60s}
if [[ -n ${ZENTRI_LLM_MODEL:-} && -z ${ZENTRI_LLM_BASE_URL:-} ]]; then
  export ZENTRI_LLM_BASE_URL=$url/v1
fi

echo "=== hash embedder"
"$bin/zentri-server" intents calibrate --embedder hash ${args[@]+"${args[@]}"}

if version=$(curl -fsS "$url/api/version" 2>/dev/null); then
  model=${ZENTRI_EMBED_MODEL:-nomic-embed-text}
  echo
  echo "=== ollama embedder: $model, server $version"
  ZENTRI_EMBED_BASE_URL=$url ZENTRI_EMBED_MODEL=$model \
    "$bin/zentri-server" intents calibrate --embedder ollama ${args[@]+"${args[@]}"}
else
  echo
  echo "=== ollama embedder: nothing answers at $url, skipped (--ollama-container starts one)"
fi
