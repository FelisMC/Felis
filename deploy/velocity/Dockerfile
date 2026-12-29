# The player proxy: the locked Velocity, the pinned Via plugins and felis-velocity; the entrypoint writes its config from the environment.

FROM --platform=$BUILDPLATFORM gradle:9.9.4-jdk25@sha256:252142bf1c383d09281569bafad41e4cd4e5bb1e08f275fe3e735adb761e20e4 AS plugin
WORKDIR /src
COPY plugins/velocity/ ./plugins/velocity/
COPY plugins/shared/ ./plugins/shared/
RUN cd plugins/velocity \
    && gradle --no-daemon --console=plain --init-script ../shared/build-progress.gradle clean build \
    && set -- build/libs/felis-velocity-*.jar \
    && if [ "$#" -ne 1 ]; then echo "the felis-velocity build must produce exactly one plugin jar" >&2; exit 1; fi \
    && cp "$1" /felis-velocity.jar

# Velocity 4 refuses to start on a Java older than 25.
FROM eclipse-temurin:25-jre@sha256:daac5882d913911e9e6a8636545b89fa774963a97a2f18f57825d288246ff15a
ARG VELOCITY_JAR_URL
ARG VELOCITY_JAR_SHA256
# Via versions supporting the locked game protocol; passed from deploy/game-stack.lock.
ARG VIAVERSION_VERSION
ARG VIAVERSION_SHA256
ARG VIABACKWARDS_VERSION
ARG VIABACKWARDS_SHA256
ARG VIAREWIND_VERSION
ARG VIAREWIND_SHA256
RUN set -eu; \
    for v in \
      "${VELOCITY_JAR_URL:-}" "${VELOCITY_JAR_SHA256:-}" \
      "${VIAVERSION_VERSION:-}" "${VIAVERSION_SHA256:-}" \
      "${VIABACKWARDS_VERSION:-}" "${VIABACKWARDS_SHA256:-}" \
      "${VIAREWIND_VERSION:-}" "${VIAREWIND_SHA256:-}"; do \
      if [ -z "$v" ]; then \
        echo "ERROR: VELOCITY_JAR_* and VIA* build-args are required (deploy/game-stack.lock)" >&2; exit 1; \
      fi; \
    done; \
    apt-get update && apt-get install -y --no-install-recommends curl ca-certificates unzip; \
    mkdir -p /opt/velocity/plugins; \
    fetch() { \
      curl -fsSL --retry 5 --retry-delay 2 "$1" -o "$2"; \
      echo "$3  $2" | sha256sum -c; \
    }; \
    fetch "$VELOCITY_JAR_URL" /opt/velocity/velocity.jar "$VELOCITY_JAR_SHA256"; \
    via="https://github.com/ViaVersion"; \
    fetch "$via/ViaVersion/releases/download/$VIAVERSION_VERSION/ViaVersion-$VIAVERSION_VERSION.jar" /opt/velocity/plugins/ViaVersion.jar "$VIAVERSION_SHA256"; \
    fetch "$via/ViaBackwards/releases/download/$VIABACKWARDS_VERSION/ViaBackwards-$VIABACKWARDS_VERSION.jar" /opt/velocity/plugins/ViaBackwards.jar "$VIABACKWARDS_SHA256"; \
    fetch "$via/ViaRewind/releases/download/$VIAREWIND_VERSION/ViaRewind-$VIAREWIND_VERSION.jar" /opt/velocity/plugins/ViaRewind.jar "$VIAREWIND_SHA256"; \
    lang=/opt/velocity/lang; \
    mkdir -p "$lang"; \
    unzip -q -j /opt/velocity/velocity.jar 'com/velocitypowered/proxy/l10n/*.properties' -d "$lang"; \
    refused="velocity.error.online-mode-only"; \
    grep -q "^$refused=" "$lang/messages.properties"; \
    zh="平台没有认可这个账号。正版账号：请重新登录启动器后再试。LittleSkin 等皮肤站账号：请服主在面板的「平台 → 认证源」中添加该站。仍无法进入：请联系服主，该账号可能在全局黑名单中。"; \
    en="This platform did not accept your account. Microsoft account: sign in to your launcher again, then retry."; \
    en="$en Skin-site account such as LittleSkin: ask the owner to add the site under Platform → Authentication sources in the panel."; \
    en="$en Still refused: contact the owner, because the account may be on the global blacklist."; \
    sed -i "s|^$refused=.*|$refused=$zh\\\\n$en|" "$lang/messages.properties"; \
    apt-get purge -y curl unzip && apt-get autoremove -y && rm -rf /var/lib/apt/lists/*; \
    mkdir -p /velocity && chown 1000:1000 /velocity
COPY --from=plugin /felis-velocity.jar /opt/velocity/plugins/felis-velocity.jar
COPY deploy/velocity/entrypoint.sh /usr/local/bin/felis-entrypoint.sh
LABEL org.opencontainers.image.source="https://github.com/FelisMC/Felis" \
      org.opencontainers.image.licenses="AGPL-3.0-only AND GPL-3.0-only"
COPY LICENSE deploy/licenses/GPL-3.0.txt /usr/share/licenses/felis/
RUN --mount=type=bind,source=deploy/render-third-party-notices.sh,target=/tmp/render-notices.sh \
    --mount=type=bind,source=deploy/game-stack.lock,target=/tmp/game-stack.lock \
    /bin/sh /tmp/render-notices.sh velocity /usr/share/licenses/felis/THIRD_PARTY_NOTICES /tmp/game-stack.lock \
    && chmod 0755 /usr/share/licenses /usr/share/licenses/felis \
    && chmod 0644 /usr/share/licenses/felis/*

# /velocity is the proxy's writable working directory; the chart mounts an emptyDir there.
WORKDIR /velocity
USER 1000:1000
ENV FELIS_GAME_PORT=25565
EXPOSE 25565
ENTRYPOINT ["/bin/sh", "/usr/local/bin/felis-entrypoint.sh"]
