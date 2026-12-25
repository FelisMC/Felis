#!/bin/bash
# Run loader compile gates on JDK 25; initial Minecraft download/remapping may take several minutes.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

# Six attempts wait about 30 seconds in total for a mod repository that answers 5xx.
for module in fabric forge neoforge; do
  echo "==> plugins/${module}: ./gradlew --no-daemon build"
  ( cd "plugins/$module" && ./gradlew --no-daemon -Dorg.gradle.internal.repository.max.tentatives=6 build )
done
