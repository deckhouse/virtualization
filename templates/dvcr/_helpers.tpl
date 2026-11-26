{{- define "dvcr.isEnabled" -}}
{{- if eq (include "hasValidModuleConfig" . ) "true" -}}
true
{{- end }}
{{- end }}

{{- define "dvcr.isGarbageCollection" -}}
{{- .Values.virtualization.internal | dig "dvcr" "garbageCollectionModeEnabled" "false" | default "false" -}}
{{- end }}

{{- define "dvcr.envs" -}}
- name: REGISTRY_HTTP_TLS_CERTIFICATE
  value: /etc/ssl/docker/tls.crt
- name: REGISTRY_HTTP_TLS_KEY
  value: /etc/ssl/docker/tls.key

- name: REGISTRY_HTTP_SECRET
  valueFrom:
    secretKeyRef:
      name: dvcr-secrets
      key: salt

{{- /* The registry always initializes OpenTelemetry and defaults to OTLP on localhost:4318, which nothing listens on. */}}
- name: OTEL_TRACES_EXPORTER
  value: none

{{- if eq (.Values.virtualization.internal.moduleConfig | dig "dvcr" "storage" "type" "") "PersistentVolumeClaim" }}
- name: REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY
  value: "/var/lib/registry"
{{- end }}
{{- end }}

{{- define "dvcr.envs.garbageCollection" -}}
{{- if eq (.Values.virtualization.internal.moduleConfig | dig "dvcr" "storage" "type" "") "PersistentVolumeClaim" }}
- name: REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY
  value: "/var/lib/registry"
{{- end }}
{{- end }}


{{- define "dvcr.volumeMounts" -}}
- name: "dvcr-config"
  mountPath: "/etc/docker/registry"

{{- if eq (.Values.virtualization.internal.moduleConfig | dig "dvcr" "storage" "type" "") "PersistentVolumeClaim" }}
- name: data
  mountPath: /var/lib/registry/
{{- end }}

- mountPath: /etc/ssl/docker
  name: dvcr-tls
  readOnly: true

- name: auth
  mountPath: /auth
  readOnly: true

{{- end -}}

{{- define "dvcr.volumeMounts.garbageCollection" -}}
- name: "dvcr-config"
  mountPath: "/etc/docker/registry"
{{- if eq (.Values.virtualization.internal.moduleConfig | dig "dvcr" "storage" "type" "") "PersistentVolumeClaim" }}
- name: data
  mountPath: /var/lib/registry/
{{- end }}
{{- end -}}


{{- define "dvcr.volumes" -}}
- name: dvcr-config
  configMap:
    name: dvcr-config

{{- if eq (.Values.virtualization.internal.moduleConfig | dig "dvcr" "storage" "type" "") "PersistentVolumeClaim" }}
- name: data
  persistentVolumeClaim:
    claimName: dvcr
{{- end }}

- name: dvcr-tls
  secret:
    secretName: dvcr-tls

- name: auth
  secret:
    secretName: dvcr-secrets
    items:
    - key: htpasswd
      path: htpasswd
    - key: passwordRW
      path: passwordRW
    - key: passwordRO
      path: passwordRO
    - key: tokenPublicKey
      path: tokenPublicKey
{{- end -}}


{{- define "dvcr.helm_lib_deployment_strategy_and_replicas_for_ha" -}}
{{- if eq (include "dvcr.isGarbageCollection" . ) "true" }}
replicas: 1
strategy:
  type: Recreate
{{- else if eq (.Values.virtualization.internal.moduleConfig | dig "dvcr" "storage" "type" "") "PersistentVolumeClaim" }}
replicas: 1
strategy:
  type: Recreate
{{- end }}
{{- end -}}

{{- define "dvcr.generate_dockercfg" -}}
  {{- $registry := index . 1 -}}
  {{- $user := index . 2 -}}
  {{- $password := index . 3 | b64dec -}}
  .dockerconfigjson:  {{ printf "{\"auths\": {\"%s\": {\"auth\": \"%s\"}}}" $registry (printf "%s:%s" $user $password | b64enc) | b64enc }}
{{- end -}}


{{- define "dvcr.get_registry" -}}
  {{- $context := index . 0 -}}
{{- printf "dvcr.d8-%s.svc" $context.Chart.Name }}
{{- end -}}

{{- /*
  Nodes reach DVCR through a RegistryUpstream since Deckhouse 1.78, which applies it on nodes
  without the registry agent too. Before 1.78 the CRD may exist, but the object reaches no node.
*/ -}}
{{- define "dvcr.registryUpstreamEnabled" -}}
  {{- $api := "deckhouse.io/v1alpha1/RegistryUpstream" -}}
  {{- if or (.Values.global.discovery.apiVersions | has $api) (.Capabilities.APIVersions.Has $api) -}}
    {{- $raw := (.Values.global).deckhouseVersion | default "dev" | toString -}}
    {{- $mm := regexFind "^v?[0-9]+[.][0-9]+" $raw -}}
    {{- if or (not $mm) (semverCompare ">= 1.78" (printf "%s.0" $mm)) -}}
true
    {{- end -}}
  {{- end -}}
{{- end -}}


