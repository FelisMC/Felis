{{- define "felis.image" -}}
{{- if .Values.image.tag -}}
{{- printf "%s:%s" .Values.image.repository .Values.image.tag -}}
{{- else if .Values.image.digest -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository .Chart.AppVersion -}}
{{- end -}}
{{- end -}}

{{/* felis.gameImage names a player-entry image: the value when set, else <image.repository>-<role> on the Felis image's tag. */}}
{{- define "felis.gameImage" -}}
{{- $root := index . 0 -}}
{{- $role := index . 1 -}}
{{- $set := index . 2 -}}
{{- if $set -}}
{{- $set -}}
{{- else -}}
{{- printf "%s-%s:%s" $root.Values.image.repository $role ($root.Values.image.tag | default $root.Chart.AppVersion) -}}
{{- end -}}
{{- end -}}

{{/* felis.customLoginImage is "true" unless the login image is the one built with this chart: the default, its digest in any registry, or a felis-login image on the Felis image's tag. */}}
{{- define "felis.customLoginImage" -}}
{{- $image := .Values.velocity.loginImage -}}
{{- $digest := .Files.Get "files/login-image-digest" | trim -}}
{{- $tag := .Values.image.tag | default .Chart.AppVersion -}}
{{- if not (or (not $image) (and $digest (hasSuffix $digest $image)) (hasSuffix (printf "felis-login:%s" $tag) $image)) -}}
true
{{- end -}}
{{- end -}}

{{/* felis.pgMajor is the PostgreSQL major version an image tag names, or "" when the tag names none. */}}
{{- define "felis.pgMajor" -}}
{{- trimPrefix "postgres:" (regexFind "postgres:[0-9]+" .) -}}
{{- end -}}

{{- define "felis.labels" -}}
{{- include "felis.ownedLabels" (dict "root" . "owner" .Release.Service) -}}
{{- end -}}

{{/* felis.ownedLabels is felis.labels with the managed-by value of the given owner. */}}
{{- define "felis.ownedLabels" -}}
app.kubernetes.io/name: felis
app.kubernetes.io/managed-by: {{ .owner }}
helm.sh/chart: {{ .root.Chart.Name }}-{{ .root.Chart.Version | replace "+" "_" }}
{{- end -}}

{{- define "felis.panelHost" -}}
{{- if .Values.access.panelHostname -}}
{{- .Values.access.panelHostname -}}
{{- else if .Values.domain -}}
{{- printf "console.%s" .Values.domain -}}
{{- end -}}
{{- end -}}

{{- define "felis.adminHost" -}}
{{- if .Values.access.adminHostname -}}
{{- .Values.access.adminHostname -}}
{{- else if .Values.domain -}}
{{- printf (ternary "op-console.%s" "op.console.%s" (eq .Values.access.mode "cloudflare")) .Values.domain -}}
{{- end -}}
{{- end -}}

{{/* The root domain when only it covers both console hosts, as naming.PasskeyDomain chooses for a first install. */}}
{{- define "felis.passkeyDomain" -}}
{{- $panel := printf ".%s" (include "felis.panelHost" .) -}}
{{- $admin := printf ".%s" (include "felis.adminHost" .) -}}
{{- $root := printf ".%s" .Values.domain -}}
{{- if and .Values.domain (not (hasSuffix $panel $admin)) (hasSuffix $root $panel) (hasSuffix $root $admin) -}}
{{- .Values.domain -}}
{{- end -}}
{{- end -}}

{{- define "felis.clientIPHeader" -}}
{{- if .Values.access.clientIPHeader -}}
{{- .Values.access.clientIPHeader -}}
{{- else if eq .Values.access.mode "cloudflare" -}}
CF-Connecting-IP
{{- else if eq .Values.access.mode "reverse-proxy" -}}
X-Forwarded-For
{{- end -}}
{{- end -}}

{{- define "felis.secretValue" -}}
{{- $ns := index . 0 -}}
{{- $name := index . 1 -}}
{{- $key := index . 2 -}}
{{- $len := index . 3 -}}
{{- $existing := lookup "v1" "Secret" $ns $name -}}
{{- if and $existing $existing.data (hasKey $existing.data $key) -}}
{{- index $existing.data $key | b64dec -}}
{{- else -}}
{{- randAlphaNum $len -}}
{{- end -}}
{{- end -}}

{{/* felis.missingStringData writes only the keys the live Secret lacks, so no revision carries values felis-api may rotate later. */}}
{{- define "felis.missingStringData" -}}
{{- $live := lookup "v1" "Secret" (index . 0) (index . 1) -}}
{{- $have := dict -}}
{{- if and $live $live.data -}}{{- $have = $live.data -}}{{- end -}}
{{- $missing := dict -}}
{{- range $k, $v := index . 2 -}}
{{- if not (hasKey $have $k) -}}{{- $_ := set $missing $k $v -}}{{- end -}}
{{- end -}}
{{- if $missing }}
stringData:
{{- range $k, $v := $missing }}
  {{ $k }}: {{ $v | quote }}
{{- end }}
{{- end -}}
{{- end -}}

{{/* The panel owns felis.toml after the first install, so upgrades keep the live copy in the given namespace. */}}
{{- define "felis.liveConfigToml" -}}
{{- $live := lookup "v1" "Secret" . "felis-config" -}}
{{- if and $live $live.data (hasKey $live.data "felis.toml") -}}
{{- index $live.data "felis.toml" | b64dec -}}
{{- end -}}
{{- end -}}

{{/* "true" when the API is reached only through the tunnel; the live Service type records a mode chosen in the panel. */}}
{{- define "felis.tunnelMode" -}}
{{- $svc := lookup "v1" "Service" .Release.Namespace "felis-api" -}}
{{- if and $svc $svc.spec -}}
{{- if eq $svc.spec.type "ClusterIP" }}true{{ end -}}
{{- else if eq .Values.access.mode "cloudflare" -}}
true
{{- end -}}
{{- end -}}

{{/* "true" when the reaper archives and removes worlds, uploading each from its node through the archive service. */}}
{{- define "felis.reaperArchives" -}}
{{- if and .Values.cronjobs.reaper.enabled .Values.backups.enabled -}}
true
{{- end -}}
{{- end -}}

{{/* "true" in multi-node mode, which moves every backup and restore through the archive volume. */}}
{{- define "felis.distributed" -}}
{{- if .Values.distributed.enabled -}}
{{- if not .Values.backups.enabled -}}
{{- fail "distributed.enabled needs backups.enabled: multi-node backups and moves go through the archive volume" -}}
{{- end -}}
true
{{- end -}}
{{- end -}}

{{/* "true" when any controller may run the control plane on replicated volumes. */}}
{{- define "felis.controllerHA" -}}
{{- if .Values.controllerHA.enabled -}}
{{- if not (include "felis.distributed" .) -}}
{{- fail "controllerHA.enabled needs distributed.enabled: controller high availability builds on multi-node mode" -}}
{{- end -}}
true
{{- end -}}
{{- end -}}

{{/* felis.storageClass is the StorageClass of the chart's volumes, or "" for the cluster default. */}}
{{- define "felis.storageClass" -}}
{{- if include "felis.controllerHA" . -}}
{{- .Values.controllerHA.storageClassName -}}
{{- else -}}
{{- .Values.storageClassName -}}
{{- end -}}
{{- end -}}

{{/* "true" when the archive service runs. */}}
{{- define "felis.archiveService" -}}
{{- if or (include "felis.reaperArchives" .) (include "felis.distributed" .) (and .Values.cronjobs.offsite.enabled .Values.backups.enabled) -}}
true
{{- end -}}
{{- end -}}

{{/* felis.distributedEnv tells a control-plane container it runs in multi-node mode and which node is the controller. */}}
{{- define "felis.distributedEnv" -}}
- name: FELIS_DISTRIBUTED
  value: "true"
- name: FELIS_CONTROLLER_NODE
{{- if .Values.distributed.controllerNode }}
  value: {{ .Values.distributed.controllerNode | quote }}
{{- else }}
  valueFrom:
    fieldRef:
      fieldPath: spec.nodeName
{{- end }}
{{- if include "felis.controllerHA" . }}
- name: FELIS_CONTROLLER_HA
  value: "true"
{{- end }}
{{- end -}}

{{- define "felis.archiveURL" -}}
{{- printf "http://felis-archive.%s.svc:8090" .Values.namespaces.minecraft -}}
{{- end -}}

{{- define "felis.archiveEnv" -}}
- name: FELIS_ARCHIVE_URL
  value: {{ include "felis.archiveURL" . | quote }}
- name: FELIS_ARCHIVE_KEY
  valueFrom:
    secretKeyRef:
      name: felis-archive-key
      key: key
{{- end -}}

{{/* felis.offsiteSyncArgs are the felis-offsite CronJob's arguments as a JSON list, which the felis-api-jobs policy admits verbatim. */}}
{{- define "felis.offsiteSyncArgs" -}}
{{- $args := list "offsite" "sync" "-if-configured" "-config" "/etc/felis/felis.toml" "-env-file" "" "-db-dir" "/var/backups/felis" "-state-dir" "" "-status-configmap" "felis-offsite-status" -}}
{{- if include "felis.archiveService" . -}}
{{- $args = concat $args (list "-archive-url" (include "felis.archiveURL" .)) -}}
{{- else -}}
{{- $args = concat $args (list "-backup-pvc" "") -}}
{{- end -}}
{{- if .Values.uploads.enabled -}}
{{- $args = concat $args (list "-uploads-dir" "/var/lib/felis/uploads") -}}
{{- else -}}
{{- $args = concat $args (list "-uploads-pvc" "") -}}
{{- end -}}
{{- toJson $args -}}
{{- end -}}

{{/* felis.controlPlanePlacement places a control-plane pod; under controller HA it shares the database's node, since a replicated volume attaches to one node at a time. */}}
{{- define "felis.controlPlanePlacement" -}}
{{- include "felis.placement" (dict "root" . "withDatabase" true "failover" true) -}}
{{- end -}}

{{/* felis.servicePlacement is felis.controlPlanePlacement for a service that must keep running when the node is short of memory. */}}
{{- define "felis.servicePlacement" -}}
{{- include "felis.placement" (dict "root" . "withDatabase" true "failover" true "priority" "system-node-critical") -}}
{{- end -}}

{{/* felis.floatingPlacement places a control-plane service that mounts no volume another pod shares. */}}
{{- define "felis.floatingPlacement" -}}
{{- include "felis.placement" (dict "root" . "withDatabase" false "failover" true "priority" "system-node-critical") -}}
{{- end -}}

{{/* felis.watchdogPlacement prefers the database's node and runs on any other controller while that one is lost. */}}
{{- define "felis.watchdogPlacement" -}}
{{- include "felis.placement" (dict "root" . "withDatabase" false "nearDatabase" true "failover" true) -}}
{{- end -}}

{{/* felis.placement lets every platform pod start on a full disk, since those pods free the space; with failover under controller high availability, pods leave an unreachable controller after 30 seconds. */}}
{{- define "felis.placement" -}}
{{- $root := .root -}}
{{- $ha := include "felis.controllerHA" $root -}}
{{- $parts := list (printf "priorityClassName: %s" (.priority | default "system-cluster-critical")) -}}
{{- with $root.Values.controlPlane.nodeSelector -}}
{{- $parts = append $parts (printf "nodeSelector:%s" (toYaml . | nindent 2)) -}}
{{- end -}}
{{- $affinity := dict -}}
{{- if $root.Values.controlPlane.requireControlPlaneNode -}}
{{- $controlPlane := dict "matchExpressions" (list (dict "key" "node-role.kubernetes.io/control-plane" "operator" "Exists")) -}}
{{- $controller := dict "matchExpressions" (list (dict "key" "felis.node-restriction.kubernetes.io/role" "operator" "In" "values" (list "controller"))) -}}
{{- $_ := set $affinity "nodeAffinity" (dict "requiredDuringSchedulingIgnoredDuringExecution" (dict "nodeSelectorTerms" (list $controlPlane $controller))) -}}
{{- end -}}
{{- $database := dict "labelSelector" (dict "matchLabels" (dict "app.kubernetes.io/name" "felis" "app.kubernetes.io/component" "postgres")) "namespaces" (list $root.Release.Namespace) "topologyKey" "kubernetes.io/hostname" -}}
{{- if and $ha .withDatabase -}}
{{- $_ := set $affinity "podAffinity" (dict "requiredDuringSchedulingIgnoredDuringExecution" (list $database)) -}}
{{- else if and $ha .nearDatabase -}}
{{- $_ := set $affinity "podAffinity" (dict "preferredDuringSchedulingIgnoredDuringExecution" (list (dict "weight" 100 "podAffinityTerm" $database))) -}}
{{- end -}}
{{- with $affinity -}}
{{- $parts = append $parts (printf "affinity:%s" (toYaml . | nindent 2)) -}}
{{- end -}}
{{- $tolerations := list (dict "key" "node.kubernetes.io/disk-pressure" "operator" "Exists" "effect" "NoSchedule") -}}
{{- if and $ha .failover -}}
{{- range list "node.kubernetes.io/unreachable" "node.kubernetes.io/not-ready" -}}
{{- $tolerations = append $tolerations (dict "key" . "operator" "Exists" "effect" "NoExecute" "tolerationSeconds" 30) -}}
{{- end -}}
{{- end -}}
{{- $parts = append $parts (printf "tolerations:%s" (toYaml $tolerations | nindent 2)) -}}
{{- join "\n" $parts -}}
{{- end -}}

{{/* felis.apiOwnedSecrets are the Opaque Secrets felis-api writes, as a list both RBAC and CEL read. */}}
{{- define "felis.apiOwnedSecrets" -}}
["felis-config", "felis-cloudflared", "felis-uploads-s3", "felis-offsite"]
{{- end -}}

{{/* felis.apiRotatedSecrets are the generated credentials whose values felis-api rotates. */}}
{{- define "felis.apiRotatedSecrets" -}}
["felis-ops-token", "felis-service-token", "felis-limbo-token", "felis-build-token", "felis-mod-token", "felis-forwarding-secret", "felis-registry-auth", "felis-db-password"]
{{- end -}}

{{/* felis.metricsPorts maps each component that serves metrics to its port. */}}
{{- define "felis.metricsPorts" -}}
api: 9090
operator: 8080
{{- end -}}

{{/* felis.tunnelPort takes players from the platform's programs, whose PROXY header names each player's address. */}}
{{- define "felis.tunnelPort" -}}
{{- ternary 25567 25566 (eq (int .Values.velocity.gamePort) 25566) -}}
{{- end -}}

{{/* felis.dnsEgress lets a pod resolve names through the cluster DNS. */}}
{{- define "felis.dnsEgress" -}}
- to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: kube-system
      podSelector:
        matchLabels:
          k8s-app: kube-dns
  ports:
    - protocol: UDP
      port: 53
    - protocol: TCP
      port: 53
{{- end -}}

{{/* felis.downloadProxyEnv is the variable named by the second element of the list passed in, holding the download proxy when one is set. */}}
{{- define "felis.downloadProxyEnv" -}}
{{- if (index . 0).Values.downloads.httpsProxy -}}
- name: {{ index . 1 }}
  valueFrom:
    secretKeyRef:
      name: felis-download-proxy
      key: https
{{- end -}}
{{- end -}}

{{/* felis.downloadProxyEgress lets a pod reach the download proxy, which may have a private address; a proxy given by name can be anywhere on its port. */}}
{{- define "felis.downloadProxyEgress" -}}
{{- with .Values.downloads.httpsProxy -}}
{{- $proxy := urlParse (contains "://" . | ternary . (printf "http://%s" .)) -}}
{{- $host := $proxy.hostname -}}
{{- $port := regexFind ":[0-9]+$" $proxy.host | trimPrefix ":" | default (dict "http" "80" "https" "443" | dig $proxy.scheme "1080") -}}
- ports:
    - protocol: TCP
      port: {{ $port }}
  {{- if regexMatch "^[0-9.]+$" $host }}
  to:
    - ipBlock:
        cidr: {{ $host }}/32
  {{- else if contains ":" $host }}
  to:
    - ipBlock:
        cidr: {{ printf "%s/128" $host | quote }}
  {{- end }}
{{- end -}}
{{- end -}}

{{/* felis.publicInternetPeers are the public IPv4 and IPv6 internet less the addresses in the list passed in. */}}
{{- define "felis.publicInternetPeers" -}}
- ipBlock:
    cidr: 0.0.0.0/0
    except:
      - 0.0.0.0/8
      - 10.0.0.0/8
      - 100.64.0.0/10
      - 127.0.0.0/8
      - 169.254.0.0/16
      - 172.16.0.0/12
      - 192.168.0.0/16
      - 224.0.0.0/4
      - 240.0.0.0/4
      {{- range . }}
      {{- if not (contains ":" .) }}
      - {{ . | quote }}
      {{- end }}
      {{- end }}
- ipBlock:
    cidr: "::/0"
    except:
      - "::1/128"
      - "fc00::/7"
      - "fe80::/10"
      - "ff00::/8"
      {{- range . }}
      {{- if contains ":" . }}
      - {{ . | quote }}
      {{- end }}
      {{- end }}
{{- end -}}

{{/* felis.containerSecurityContext is the restricted securityContext every Felis container runs with. */}}
{{- define "felis.containerSecurityContext" -}}
privileged: false
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: ["ALL"]
{{- end -}}

{{/* felis.schemaGap is non-empty when the second schema lacks a key of the first, at any depth. */}}
{{- define "felis.schemaGap" -}}
{{- $live := index . 1 -}}
{{- range $key, $shipped := index . 0 -}}
{{- if not (hasKey $live $key) -}}
true
{{- else if and (kindIs "map" $shipped) (kindIs "map" (get $live $key)) -}}
{{- include "felis.schemaGap" (list $shipped (get $live $key)) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* felis.requireCurrentCRD stops an upgrade over an older CRD, from which the API server would drop every new field. */}}
{{- define "felis.requireCurrentCRD" -}}
{{- $shipped := .Files.Get "crds/felis.lolicon.best_minecraftservers.yaml" | fromYaml -}}
{{- with lookup "apiextensions.k8s.io/v1" "CustomResourceDefinition" "" "minecraftservers.felis.lolicon.best" -}}
{{- if include "felis.schemaGap" (list (index $shipped.spec.versions 0).schema (index .spec.versions 0).schema) -}}
{{- fail (printf "the MinecraftServer CRD in this cluster is older than chart %s, and Helm does not update it. Nothing was changed. Run this, then repeat the upgrade: helm show crds oci://ghcr.io/felismc/charts/felis --version %s | kubectl apply --server-side --force-conflicts -f -" $.Chart.Version $.Chart.Version) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* "true" when the live PostgreSQL should run and has no ready replica, which this upgrade may be about to repair; `felis db recover` scales it to 0. */}}
{{- define "felis.databaseDown" -}}
{{- with lookup "apps/v1" "Deployment" .Release.Namespace "felis-postgres" -}}
{{- if and (ge (int (dig "spec" "replicas" 1 .)) 1) (lt (int (dig "status" "readyReplicas" 0 .)) 1) -}}
true
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "felis.dbBackupPod" -}}
{{- $root := .root -}}
metadata:
  labels:
    app.kubernetes.io/name: felis
    app.kubernetes.io/component: db-backup
    app.kubernetes.io/part-of: felis-control-plane
spec:
  serviceAccountName: felis-db-backup
  automountServiceAccountToken: false
  {{- with include "felis.controlPlanePlacement" $root }}{{ . | nindent 2 }}{{- end }}
  restartPolicy: Never
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    runAsGroup: 65532
    fsGroup: 65532
    # Keeps earlier 0600 bundles private; a recursive fsGroup pass would make them group-writable on every mount.
    fsGroupChangePolicy: OnRootMismatch
    seccompProfile:
      type: RuntimeDefault
  initContainers:
    - name: install-self
      image: {{ include "felis.image" $root }}
      imagePullPolicy: {{ $root.Values.image.pullPolicy }}
      command: ["/usr/local/bin/felis"]
      args: ["install-self", "--to", "/felis/bin"]
      securityContext:
        {{- include "felis.containerSecurityContext" . | nindent 8 }}
      volumeMounts:
        - name: felis-bin
          mountPath: /felis/bin
  containers:
    # The PostgreSQL image supplies pg_dump and psql at the server's own version.
    - name: db-backup
      image: {{ $root.Values.postgres.image }}
      command: ["/felis/bin/felis"]
      args: ["db", "backup", "-config", "/etc/felis/felis.toml", "-label", {{ .label | quote }}, "-state-dir", "", "-no-servers", "-dir", "/var/backups/felis"{{ if .skipUnreachable }}, "-skip-unreachable"{{ end }}]
      env:
        - name: HOME
          value: /tmp
      securityContext:
        {{- include "felis.containerSecurityContext" . | nindent 8 }}
      volumeMounts:
        - name: felis-bin
          mountPath: /felis/bin
          readOnly: true
        - name: config
          mountPath: /etc/felis
          readOnly: true
        - name: backups
          mountPath: /var/backups/felis
        - name: tmp
          mountPath: /tmp
  volumes:
    - name: felis-bin
      emptyDir:
        sizeLimit: 256Mi
    - name: config
      secret:
        secretName: felis-config
    - name: backups
      persistentVolumeClaim:
        claimName: felis-backups
    - name: tmp
      emptyDir: {}
{{- end -}}

{{- define "felis.configToml" -}}
{{- $root := .root -}}
{{- $dbPass := .dbPass -}}
{{- $panelHost := include "felis.panelHost" $root -}}
{{- $adminHost := include "felis.adminHost" $root -}}
{{- $clientIPHeader := include "felis.clientIPHeader" $root -}}
[server]
listen = ":8080"
root_domain = {{ $root.Values.domain | quote }}

[database]
url = {{ printf "postgres://felis:%s@felis-postgres.%s.svc.cluster.local:5432/felis?sslmode=disable" $dbPass $root.Release.Namespace | quote }}

[k8s]
namespace = {{ $root.Values.namespaces.minecraft | quote }}

[archive]
local_path = "/backups"

[registry]
url = {{ printf "registry.%s.svc:5000" $root.Release.Namespace | quote }}
build_namespace = {{ $root.Values.namespaces.build | quote }}
{{- if $root.Values.uploads.enabled }}
user_uploads_context = "/var/lib/felis/uploads"
{{- end }}

[velocity]
game_port = {{ $root.Values.velocity.gamePort }}
lobby_enabled = {{ if $root.Values.velocity.lobbyEula }}true{{ else }}false{{ end }}

[auth]
panel_hostname = {{ $panelHost | quote }}
admin_hostname = {{ $adminHost | quote }}
{{- with include "felis.passkeyDomain" $root }}
passkey_domain = {{ . | quote }}
{{- end }}
{{- if eq $root.Values.access.mode "cloudflare" }}
{{- if $root.Values.access.cloudflareAccessAud }}
access_jwt_aud = {{ $root.Values.access.cloudflareAccessAud | quote }}
{{- else }}
access_jwt_aud = "cloudflare-tunnel"
{{- end }}
{{- if $root.Values.access.cloudflareAccessTeamDomain }}
access_team_domain = {{ $root.Values.access.cloudflareAccessTeamDomain | quote }}
{{- end }}
{{- end }}
{{- if $clientIPHeader }}
client_ip_header = {{ $clientIPHeader | quote }}
{{- end }}
{{- if $root.Values.access.trustedProxies }}
trusted_proxies = [{{- range $i, $cidr := $root.Values.access.trustedProxies }}{{ if $i }}, {{ end }}{{ $cidr | quote }}{{- end }}]
{{- else if eq $root.Values.access.mode "cloudflare" }}
trusted_proxies = ["127.0.0.1/32", "::1/128"]
{{- else if eq $root.Values.access.mode "reverse-proxy" }}
trusted_proxies = ["10.42.0.1/32", "127.0.0.1/32", "::1/128"]
{{- end }}
{{- end -}}
