{{- /*
The broker config, rendered into the gh-token-broker-config ConfigMap (key
config.yaml). githubApp is composed here: appId from values, privateKeyPath
fixed (the key is mounted from the operator-created Secret, never from
values).

Kept in one place so both the ConfigMap and the checksum/config annotation
on the Deployment pod template use the exact same data. Hashing this dict is
therefore a hash over the rendered config: any values change that alters it
rolls the pod, and an unrelated values change leaves the hash untouched.
*/ -}}
{{- define "gh-token-broker.config" -}}
{{ toYaml (dict
      "server" .Values.server
      "oidc" .Values.oidc
      "githubApp" (dict
        "appId" .Values.githubApp.appId
        "privateKeyPath" "/etc/gh-token-broker/app.pem"
      )
      "policies" .Values.policies
    ) }}
{{- end }}
{{- /*
The HTTP port, derived from server.bind (the form ":<port>"). Every
rendered port (containerPort, Service port, test URL, NOTES URL) uses
this helper, so server.bind is the one place the port is set. An
empty bind or a bind not of the form ":<port>" falls back to 8080.
The rendered broker config still carries server.bind verbatim.
*/ -}}
{{- define "gh-token-broker.port" -}}
{{- $port := trimPrefix ":" (.Values.server.bind | toString) -}}
{{- if and (hasPrefix ":" (.Values.server.bind | toString)) (regexFind "^[0-9]+$" $port) -}}
{{- $port -}}
{{- else -}}
{{- "8080" -}}
{{- end -}}
{{- end }}
