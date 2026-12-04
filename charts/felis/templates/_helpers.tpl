{{- define "felis.image" -}}
{{- printf "%s:%s" .Values.image.repository .Values.image.tag -}}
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

{{- define "felis.controlPlanePlacement" -}}
{{- $parts := list -}}
{{- with .Values.controlPlane.nodeSelector -}}
{{- $parts = append $parts (printf "nodeSelector:%s" (toYaml . | nindent 2)) -}}
{{- end -}}
{{- if .Values.controlPlane.requireControlPlaneNode -}}
{{- $aff := "affinity:\n  nodeAffinity:\n    requiredDuringSchedulingIgnoredDuringExecution:\n      nodeSelectorTerms:\n        - matchExpressions:\n            - key: node-role.kubernetes.io/control-plane\n              operator: Exists\n        - matchExpressions:\n            - key: felis.node-restriction.kubernetes.io/role\n              operator: In\n              values:\n                - controller" -}}
{{- $parts = append $parts $aff -}}
{{- end -}}
{{- join "\n" $parts -}}
{{- end -}}
