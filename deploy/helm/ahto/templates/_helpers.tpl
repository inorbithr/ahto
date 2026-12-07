{{- define "ahto.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "ahto.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "ahto.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Labels every object carries; a new template includes this and the selector below. */}}
{{- define "ahto.labels" -}}
helm.sh/chart: {{ include "ahto.chart" . }}
{{ include "ahto.selectorLabels" . }}
app.kubernetes.io/version: {{ .Values.image.tag | default .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "ahto.selectorLabels" -}}
app.kubernetes.io/name: {{ include "ahto.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "ahto.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "ahto.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "ahto.image" -}}
{{- if .Values.image.digest -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | default .Chart.AppVersion) -}}
{{- end -}}
{{- end }}

{{- define "ahto.claimName" -}}
{{- default (include "ahto.fullname" .) .Values.persistence.existingClaim }}
{{- end }}

{{/* The query service's image: its own repository, tag or digest where set, else the gateway's. */}}
{{- define "ahto.queryServiceImage" -}}
{{- $i := .Values.queryService.image -}}
{{- $repo := default .Values.image.repository $i.repository -}}
{{- if $i.digest -}}
{{- printf "%s@%s" $repo $i.digest -}}
{{- else if $i.tag -}}
{{- printf "%s:%s" $repo $i.tag -}}
{{- else if $i.repository -}}
{{- printf "%s:%s" $repo .Chart.AppVersion -}}
{{- else -}}
{{- include "ahto.image" . -}}
{{- end -}}
{{- end }}

{{/* The query service's pod labels. Its name differs from the gateway's on purpose: the gateway's Service selects by ahto.selectorLabels and must never reach these pods. */}}
{{- define "ahto.queryServiceSelectorLabels" -}}
app.kubernetes.io/name: {{ include "ahto.name" . }}-query-service
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/* The ahto.yaml: .Values.config, with p2p.announce set from p2p.announce or p2p.announceHost when either is given. Peers outside the cluster dial what a pod announces, so a pod that announces nothing is known only by its private pod address. */}}
{{- define "ahto.config" -}}
{{- $cfg := deepCopy .Values.config -}}
{{- $ann := list -}}
{{- if .Values.p2p.announce -}}
{{- $ann = .Values.p2p.announce -}}
{{- else if .Values.p2p.announceHost -}}
{{- $host := toString .Values.p2p.announceHost -}}
{{- $port := int (default .Values.p2p.port .Values.p2p.announcePort) -}}
{{- $proto := "dns" -}}
{{- if regexMatch "^[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+$" $host -}}{{- $proto = "ip4" -}}{{- else if contains ":" $host -}}{{- $proto = "ip6" -}}{{- end -}}
{{- $ann = list (printf "/%s/%s/udp/%d/quic-v1" $proto $host $port) (printf "/%s/%s/tcp/%d" $proto $host $port) -}}
{{- end -}}
{{- if $ann -}}
{{- $p2p := default dict $cfg.p2p -}}
{{- $_ := set $p2p "announce" $ann -}}
{{- $_ := set $cfg "p2p" $p2p -}}
{{- end -}}
{{- toYaml $cfg -}}
{{- end }}
