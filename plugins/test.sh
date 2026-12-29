#!/bin/bash
# Run Java self-tests on JDK 25 with pinned Gradle wrappers and verified module dependencies.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# adventure-api 5.2.0 is what velocity-api 4.4.1 resolves through its adventure-bom.
fetch() { # relpath sha256 -> path
  local rel="$1" want="$2" file base
  file="$work/$(basename "$rel")"
  for base in \
    https://repo1.maven.org/maven2/net/kyori \
    https://maven-central.storage-download.googleapis.com/maven2/net/kyori; do
    if curl -fsSL --retry 3 --retry-delay 2 -o "$file" "$base/$rel"; then
      break
    fi
  done
  printf '%s  %s\n' "$want" "$file" | sha256sum -c - >&2 || return 1
  printf '%s\n' "$file"
}
adventure_api="$(fetch "adventure-api/5.2.0/adventure-api-5.2.0.jar" \
  7e52fe7190be3e87b3b3f71712cfa12315fcd27109f302a7b440c12f01fae827)"
adventure_key="$(fetch "adventure-key/5.2.0/adventure-key-5.2.0.jar" \
  0184d173200e2eef8fbc791f622d1d58fd459f8930c616b5a4fe79e83eda6c55)"

echo "==> ControlRoundTripTest (felis:control codec, shared)"
mkdir -p "$work/shared-classes"
javac -d "$work/shared-classes" \
  plugins/shared/src/main/java/best/lolicon/felis/link/*.java \
  plugins/shared/test/best/lolicon/felis/link/ControlRoundTripTest.java
java -cp "$work/shared-classes" best.lolicon.felis.link.ControlRoundTripTest

echo "==> FelisApiClientTest (request paths cannot be re-aimed, shared)"
javac -d "$work/shared-classes" \
  plugins/shared/src/main/java/best/lolicon/felis/link/*.java \
  plugins/shared/test/best/lolicon/felis/link/FelisApiClientTest.java
java -cp "$work/shared-classes" best.lolicon.felis.link.FelisApiClientTest

echo "==> FelisApiClientRetryTest (which failures are retried, request timeout, shared)"
javac -d "$work/shared-classes" \
  plugins/shared/src/main/java/best/lolicon/felis/link/*.java \
  plugins/shared/test/best/lolicon/felis/link/FelisApiClientRetryTest.java
java -cp "$work/shared-classes" best.lolicon.felis.link.FelisApiClientRetryTest

echo "==> LinkConfigLoaderTest (env/file precedence, template, timeouts, shared)"
javac -d "$work/shared-classes" \
  plugins/shared/src/main/java/best/lolicon/felis/link/*.java \
  plugins/shared/test/best/lolicon/felis/link/LinkConfigLoaderTest.java
java -cp "$work/shared-classes" best.lolicon.felis.link.LinkConfigLoaderTest

echo "==> ExperienceConfigTest (a damaged settings file falls back to the defaults, shared)"
javac -d "$work/shared-classes" \
  plugins/shared/src/main/java/best/lolicon/felis/link/*.java \
  plugins/shared/test/best/lolicon/felis/link/ExperienceConfigTest.java
java -cp "$work/shared-classes" best.lolicon.felis.link.ExperienceConfigTest

echo "==> ModLinkTest (the loader mods' shared /link, shared)"
javac -d "$work/shared-classes" \
  plugins/shared/src/main/java/best/lolicon/felis/link/*.java \
  plugins/shared/test/best/lolicon/felis/link/ModLinkTest.java
java -cp "$work/shared-classes" best.lolicon.felis.link.ModLinkTest

echo "==> ControlPolicyTest (who may send what on felis:control, velocity)"
mkdir -p "$work/policy-classes"
javac -d "$work/policy-classes" \
  plugins/shared/src/main/java/best/lolicon/felis/link/*.java \
  plugins/velocity/src/main/java/best/lolicon/felis/velocity/ControlPolicy.java \
  plugins/velocity/src/main/java/best/lolicon/felis/velocity/LinkGate.java \
  plugins/velocity/src/main/java/best/lolicon/felis/velocity/FrameBudget.java \
  plugins/velocity/test/best/lolicon/felis/velocity/ControlPolicyTest.java \
  plugins/velocity/test/best/lolicon/felis/velocity/LinkGateTest.java
java -cp "$work/policy-classes" best.lolicon.felis.velocity.ControlPolicyTest

echo "==> LinkGateTest (outage fallback + frame budget, velocity)"
java -cp "$work/policy-classes" best.lolicon.felis.velocity.LinkGateTest

echo "==> ServerListSourceTest (saved server list for a restart during an outage, velocity)"
mkdir -p "$work/list-classes"
javac -d "$work/list-classes" \
  plugins/shared/src/main/java/best/lolicon/felis/link/*.java \
  plugins/velocity/src/main/java/best/lolicon/felis/velocity/ServerListSource.java \
  plugins/velocity/test/best/lolicon/felis/velocity/ServerListSourceTest.java
java -cp "$work/list-classes" best.lolicon.felis.velocity.ServerListSourceTest

echo "==> ApiPoolTest (bounded felis-api pool, non-overlapping repeats, velocity)"
mkdir -p "$work/pool-classes"
javac -d "$work/pool-classes" \
  plugins/velocity/src/main/java/best/lolicon/felis/velocity/BoundedExecutor.java \
  plugins/velocity/src/main/java/best/lolicon/felis/velocity/SkipIfRunning.java \
  plugins/velocity/test/best/lolicon/felis/velocity/ApiPoolTest.java
java -cp "$work/pool-classes" best.lolicon.felis.velocity.ApiPoolTest

echo "==> InviteBookTest (/invite prompt store, velocity)"
mkdir -p "$work/velocity-classes"
javac -d "$work/velocity-classes" \
  plugins/velocity/src/main/java/best/lolicon/felis/velocity/InviteBook.java \
  plugins/velocity/test/best/lolicon/felis/velocity/InviteBookTest.java
java -cp "$work/velocity-classes" best.lolicon.felis.velocity.InviteBookTest

echo "==> OpApprovalTest (a click cannot approve an operator sign-in, velocity)"
mkdir -p "$work/op-classes"
javac -cp "$adventure_api:$adventure_key" -d "$work/op-classes" \
  plugins/shared/src/main/java/best/lolicon/felis/link/*.java \
  plugins/velocity/src/main/java/best/lolicon/felis/velocity/OpApprovalCard.java \
  plugins/velocity/src/main/java/best/lolicon/felis/velocity/OpConfirmations.java \
  plugins/velocity/test/best/lolicon/felis/velocity/OpApprovalTest.java
java -cp "$work/op-classes:$adventure_api:$adventure_key" best.lolicon.felis.velocity.OpApprovalTest

echo "==> RconStartAgentTest (RCON threads of old Minecraft are marked before they start, agent)"
mkdir -p "$work/agent-classes" "$work/agent-test-classes"
javac --release 8 -Xlint:-options -d "$work/agent-classes" plugins/agent/src/main/java/best/lolicon/felis/agent/*.java
jar --create --file "$work/rcon-start.jar" --manifest plugins/agent/manifest.txt -C "$work/agent-classes" .
javac --release 8 -Xlint:-options -d "$work/agent-test-classes" plugins/agent/test/best/lolicon/felis/agent/RconStartAgentTest.java
java -javaagent:"$work/rcon-start.jar" -cp "$work/agent-test-classes" best.lolicon.felis.agent.RconStartAgentTest

velocity_sha256="$(sed -n 's/^VELOCITY_JAR_SHA256=//p' deploy/game-stack.lock)"
if ! grep -qF "'${velocity_sha256:?}'" plugins/velocity/build.gradle; then
  echo "plugins/velocity/build.gradle compiles against another Velocity than deploy/game-stack.lock ships" >&2
  exit 1
fi

for module in velocity paper; do
  echo "==> plugins/$module: ./gradlew --no-daemon build"
  ( cd "plugins/$module" && ./gradlew --no-daemon --console=plain --init-script ../shared/build-progress.gradle build )
done

echo "==> plugins/velocity: ./gradlew --no-daemon routingTest"
( cd plugins/velocity && ./gradlew --no-daemon routingTest )

echo "==> plugins/paper: ./gradlew --no-daemon lobbyTest"
( cd plugins/paper && ./gradlew --no-daemon lobbyTest )

limbo_version="$(sed -n 's/^LIMBO_VERSION=//p' deploy/game-stack.lock)"
[ -n "$limbo_version" ] || { echo "deploy/game-stack.lock sets no LIMBO_VERSION" >&2; exit 1; }
echo "==> plugins/limbo: ./gradlew --no-daemon -PlimboVersion=${limbo_version} build loginTest clientDataTest"
( cd plugins/limbo && ./gradlew --no-daemon --console=plain --init-script ../shared/build-progress.gradle -PlimboVersion="$limbo_version" build loginTest clientDataTest )
