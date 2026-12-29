# Workloads and host commands share /usr/local/bin/felis; imported images use non-latest tags for IfNotPresent.

# Build on BUILDPLATFORM and cross-compile Go; keep the target runtime stage COPY-only to avoid QEMU.
FROM --platform=$BUILDPLATFORM node:26-trixie@sha256:92161bd46fb90ae229ff170d73c37f231bb152f52d2264b72b8ac5d00c760f21 AS panel
WORKDIR /panel
COPY panel/package*.json ./
RUN npm ci
COPY panel/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /src
ARG TARGETOS=linux
ARG TARGETARCH
# Prime the module cache first so source-only edits do not re-download deps.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=panel /panel/dist ./internal/panel/static
# Declare version after dependency downloads for cache reuse; require TARGETARCH and stamp main.version.
ARG FELIS_VERSION=dev
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="${TARGETARCH:-$(go env GOARCH)}" \
    go build -trimpath -ldflags="-s -w -X main.version=${FELIS_VERSION}" -o /out/felis ./cmd/felis \
    && install -d -m 0755 /out/licenses /out/licenses/felis \
    && install -m 0644 LICENSE /out/licenses/felis/LICENSE

# The agent runs inside servers of Minecraft before 1.16, on Java 8.
FROM --platform=$BUILDPLATFORM gradle:9.9.4-jdk25@sha256:252142bf1c383d09281569bafad41e4cd4e5bb1e08f275fe3e735adb761e20e4 AS agent
WORKDIR /src
COPY plugins/agent/ ./
RUN javac --release 8 -Xlint:-options -d classes src/main/java/best/lolicon/felis/agent/*.java \
    && jar --create --file /rcon-start.jar --manifest manifest.txt -C classes .

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
LABEL org.opencontainers.image.source="https://github.com/FelisMC/Felis" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
ENV PATH=/usr/local/bin:/usr/bin:/bin
COPY --from=build /out/licenses /usr/share/licenses
COPY --chmod=0755 --from=build /out/felis /usr/local/bin/felis
# COPY would give a --chmod=0644 to the directories it creates as well, which only root could then enter.
COPY --from=agent /rcon-start.jar /usr/local/share/felis/rcon-start.jar
# The static binary supports both distroless UID 65532 and the operator's UID 1000 on a read-only root filesystem.
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/felis"]
