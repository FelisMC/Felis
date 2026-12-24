#!/bin/bash
# Run loader compile gates on JDK 25; initial Minecraft download/remapping may take several minutes.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

for module in fabric forge neoforge; do
  echo "==> plugins/${module}: ./gradlew --no-daemon build"
  ( cd "plugins/$module" && ./gradlew --no-daemon build )
done
