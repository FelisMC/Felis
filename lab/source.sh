#!/usr/bin/env bash
# source.sh DIR serves what pack.sh packed on the lab network, under the addresses the documentation names; run as root on the runner.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
LAB=/var/lib/lab
ADDRESS=10.77.0.1
SOURCE="$LAB/source"

mkdir -p "$SOURCE"
cp -r "$1"/{tree,cli,version} "$SOURCE/"
docker load -q -i "$1/registry.tar"
rm "$1/registry.tar"
docker run -d --name source -p 127.0.0.1:5000:5000 lab-registry >/dev/null

openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=ghcr.io \
  -addext "subjectAltName=DNS:ghcr.io,DNS:github.com,DNS:raw.githubusercontent.com" \
  -keyout "$SOURCE/tls.key" -out "$SOURCE/tls.crt" 2>/dev/null
command -v nginx >/dev/null || apt-get install -yq nginx-light >/dev/null
nginx -c "$HERE/source.conf"

get() { curl -fsS --retry 10 --retry-delay 1 --retry-all-errors --cacert "$SOURCE/tls.crt" --resolve "$1:443:$ADDRESS" "https://$1$2"; }
get raw.githubusercontent.com /FelisMC/Felis/main/deploy/install.sh | cmp - "$SOURCE/tree/deploy/install.sh"
get github.com /FelisMC/Felis/releases/latest/download/SHA256SUMS | cmp - "$SOURCE/cli/SHA256SUMS"
get ghcr.io /v2/felismc/charts/felis/tags/list | jq -e '.tags | length == 1' >/dev/null
get ghcr.io '/token?service=ghcr.io&scope=repository:felismc/felis:pull' | jq -e .token >/dev/null
echo "the lab network gets Felis $(cat "$SOURCE/version")"
