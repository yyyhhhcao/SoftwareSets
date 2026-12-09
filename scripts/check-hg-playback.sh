#!/bin/bash
set -euo pipefail

repo=${MYDOUYIN_REPO:-$(cd "$(dirname "$0")/.." && pwd)}
cd "$repo"

if go run ./cmd/hgdiag --no-ablate "$@"; then
  exit 0
else
  status=$?
fi

printf '\ncheck-hg-playback: health check failed (exit %d); running v5_player ablation...\n\n' "$status" >&2
go run ./cmd/hgdiag --ablate "$@" || true
exit "$status"
