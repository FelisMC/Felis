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

{{/* felis.pgMajor is the PostgreSQL major version an image tag names, or "" when the tag names none. */}}
{{- define "felis.pgMajor" -}}
{{- trimPrefix "postgres:" (regexFind "postgres:[0-9]+" .) -}}
{{- end -}}

{{- define "felis.labels" -}}
app.kubernetes.io/name: felis
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version | replace "+" "_" }}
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
{{- printf "op.console.%s" .Values.domain -}}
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

{{/* The panel owns felis.toml after the first install, so upgrades keep the live copy. */}}
{{- define "felis.liveConfigToml" -}}
{{- $live := lookup "v1" "Secret" .Release.Namespace "felis-config" -}}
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

{{/* "true" when the archive service runs. */}}
{{- define "felis.archiveService" -}}
{{- if or (include "felis.reaperArchives" .) (include "felis.distributed" .) -}}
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
{{- end -}}

{{- define "felis.archiveEnv" -}}
- name: FELIS_ARCHIVE_URL
  value: {{ printf "http://felis-archive.%s.svc:8090" .Values.namespaces.minecraft | quote }}
- name: FELIS_ARCHIVE_KEY
  valueFrom:
    secretKeyRef:
      name: felis-archive-key
      key: key
{{- end -}}

{{/* felis.offsiteSyncArgs are the felis-offsite CronJob's arguments as a JSON list, which the felis-api-jobs policy admits verbatim. */}}
{{- define "felis.offsiteSyncArgs" -}}
{{- $args := list "offsite" "sync" "-if-configured" "-config" "/etc/felis/felis.toml" "-env-file" "" "-db-dir" "/var/backups/felis" "-state-dir" "" "-status-configmap" "felis-offsite-status" -}}
{{- if include "felis.reaperArchives" . -}}
{{- $args = concat $args (list "-archive-url" (printf "http://felis-archive.%s.svc:8090" .Values.namespaces.minecraft)) -}}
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

{{/* The built-in critical class keeps control-plane pods off the kubelet's node-pressure eviction list. */}}
{{- define "felis.controlPlanePlacement" -}}
{{- $parts := list "priorityClassName: system-cluster-critical" -}}
{{- with .Values.controlPlane.nodeSelector -}}
{{- $parts = append $parts (printf "nodeSelector:%s" (toYaml . | nindent 2)) -}}
{{- end -}}
{{- if .Values.controlPlane.requireControlPlaneNode -}}
{{- $aff := "affinity:\n  nodeAffinity:\n    requiredDuringSchedulingIgnoredDuringExecution:\n      nodeSelectorTerms:\n        - matchExpressions:\n            - key: node-role.kubernetes.io/control-plane\n              operator: Exists\n        - matchExpressions:\n            - key: felis.node-restriction.kubernetes.io/role\n              operator: In\n              values:\n                - controller" -}}
{{- $parts = append $parts $aff -}}
{{- end -}}
{{- join "\n" $parts -}}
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
        privileged: false
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities:
          drop: ["ALL"]
      volumeMounts:
        - name: felis-bin
          mountPath: /felis/bin
  containers:
    # The PostgreSQL image supplies pg_dump and psql at the server's own version.
    - name: db-backup
      image: {{ $root.Values.postgres.image }}
      command: ["/felis/bin/felis"]
      args: ["db", "backup", "-config", "/etc/felis/felis.toml", "-label", {{ .label | quote }}, "-state-dir", "", "-no-servers", "-dir", "/var/backups/felis"]
      env:
        - name: HOME
          value: /tmp
      securityContext:
        privileged: false
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities:
          drop: ["ALL"]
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
      {{- if $root.Values.backups.enabled }}
      persistentVolumeClaim:
        claimName: felis-backups
      {{- else }}
      emptyDir: {}
      {{- end }}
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
{{- if $root.Values.backups.enabled }}

[archive]
local_path = "/backups"
{{- end }}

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
