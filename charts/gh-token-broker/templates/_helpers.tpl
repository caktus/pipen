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
