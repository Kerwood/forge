{{- define "forge.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "forge.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "forge.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{ include "forge.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/*
The values that are the chart's own, not Forge's settings. The rest of the
values are Forge's config file.
*/}}
{{- define "forge.chartKeys" -}}
image imagePullSecrets service dnsService ingress httpRoute resources podAnnotations podLabels nodeSelector tolerations affinity global
{{- end -}}

{{/* Forge's settings: the values without the chart's own and the secrets. */}}
{{- define "forge.config" -}}
{{- $chartKeys := splitList " " (include "forge.chartKeys" .) -}}
{{- $config := dict -}}
{{- range $key, $value := .Values -}}
{{- if not (has $key $chartKeys) }}{{ $_ := set $config $key $value }}{{ end -}}
{{- end -}}
{{- $_ := set $config "netbird" (omit (.Values.netbird | default dict) "apiKey" "existingSecret") -}}
{{- $_ = set $config "acme" (omit (.Values.acme | default dict) "credentials" "existingSecret") -}}
{{- toYaml $config -}}
{{- end -}}

{{/* The namespace that holds the clusters, where Forge has its rights. */}}
{{- define "forge.clustersNamespace" -}}
{{- .Values.namespace | default "clusters" -}}
{{- end -}}

{{/*
Whether Forge answers DNS: it does with a DNS zone, its own or k8s.<domain>,
unless dns.server is false.
*/}}
{{- define "forge.dnsServer" -}}
{{- $dns := .Values.dns | default dict -}}
{{- if and (or $dns.zone .Values.domain) (ne (toString $dns.server) "false") }}true{{ end -}}
{{- end -}}

{{/* The port of dns.listen, like ":8053". */}}
{{- define "forge.dnsPort" -}}
{{- (.Values.dns | default dict).listen | default ":8053" | splitList ":" | last -}}
{{- end -}}

{{- define "forge.netbirdSecret" -}}
{{- .Values.netbird.existingSecret | default (printf "%s-netbird" (include "forge.fullname" .)) -}}
{{- end -}}

{{- define "forge.acmeSecret" -}}
{{- .Values.acme.existingSecret | default (printf "%s-acme-dns01" (include "forge.fullname" .)) -}}
{{- end -}}

{{/*
The settings without a default, and the secrets, so a missing one fails the
install, not Forge's startup. Forge checks the
rest when it starts.
*/}}
{{- define "forge.validate" -}}
{{- $missing := list -}}
{{- $v := .Values -}}
{{- if not $v.proxmox.templateID }}{{ $missing = append $missing "proxmox.templateID" }}{{ end -}}
{{- if $missing -}}
{{- fail (printf "required: %s. See config.example.yaml in Forge's repo." (join ", " $missing)) -}}
{{- end -}}
{{- if and $v.netbird.enabled (not (or $v.netbird.apiKey $v.netbird.existingSecret)) -}}
{{- fail "netbird.enabled needs netbird.apiKey or netbird.existingSecret" -}}
{{- end -}}
{{- if and $v.netbird.apiKey $v.netbird.existingSecret -}}
{{- fail "set netbird.apiKey or netbird.existingSecret, not both" -}}
{{- end -}}
{{- if and $v.acme.credentials $v.acme.existingSecret -}}
{{- fail "set acme.credentials or acme.existingSecret, not both" -}}
{{- end -}}
{{- end -}}
