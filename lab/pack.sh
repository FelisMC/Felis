#!/usr/bin/env bash
# pack.sh CHECKOUT VERSION OUT packs a branch the way containers.yml and release.yml publish main; the registry container on port 5000 holds its images.
set -euo pipefail
felis="$1" version="$2" out="$3"
chart="$out/chart/felis"
mkdir -p "$out/tree" "$out/cli" "$out/chart"

for digest in "$IMAGE_DIGEST" "$VELOCITY_DIGEST" "$LOGIN_DIGEST" "$LOBBY_DIGEST"; do
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "invalid build digest '$digest'"; exit 1; }
done

cp -R "$felis/charts/felis" "$chart"
awk -v d="$IMAGE_DIGEST" -v v="$VELOCITY_DIGEST" -v l="$LOGIN_DIGEST" -v b="$LOBBY_DIGEST" '
  /^[a-zA-Z_]/ { block = $1 }
  block == "image:" && /^  digest:[[:space:]]*""$/ { print "  digest: \"" d "\""; replaced++; next }
  block == "velocity:" && /^  image:[[:space:]]*""$/ { print "  image: \"ghcr.io/felismc/felis-velocity@" v "\""; replaced++; next }
  block == "velocity:" && /^  loginImage:[[:space:]]*""$/ { print "  loginImage: \"ghcr.io/felismc/felis-login@" l "\""; replaced++; next }
  block == "velocity:" && /^  lobbyImage:[[:space:]]*""$/ { print "  lobbyImage: \"ghcr.io/felismc/felis-lobby@" b "\""; replaced++; next }
  { print }
  END { if (replaced != 4) exit 2 }
' "$felis/charts/felis/values.yaml" > "$chart/values.yaml"
rendered="$(helm template felis "$chart" --namespace felis --set domain=example.com)"
for digest in "$IMAGE_DIGEST" "$VELOCITY_DIGEST" "$LOGIN_DIGEST" "$LOBBY_DIGEST"; do
  grep -Fq "@$digest" <<< "$rendered"
done
chart_version="0.0.0-main.$(date -u +%Y%m%d%H%M%S)"
helm package "$chart" --version "$chart_version" --app-version "$version" -d "$out/chart"
helm push "$out/chart/felis-$chart_version.tgz" oci://localhost:5000/felismc/charts --plain-http

cp -R "$felis/deploy" "$out/tree/deploy"
container="$(docker create localhost:5000/felismc/felis:dev)"
docker cp "$container:/usr/local/bin/felis" "$out/cli/felis-linux-amd64"
docker rm "$container" >/dev/null
(cd "$out/cli" && sha256sum felis-linux-amd64 > SHA256SUMS)
printf '%s\n' "$version" > "$out/version"

docker commit registry lab-registry >/dev/null
docker save -o "$out/registry.tar" lab-registry
rm -r "$out/chart"
du -sh "$out"/*
