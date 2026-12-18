# STS feature configuration

Tenant admins can manage external subject-token issuers in **Console → Admin → Features → Security Token Service (STS)**. Settings are saved separately for each environment.

Deploy the `console-backend-rbac` chart to each workload cluster to grant Nais API the required permissions. Helm does not create the ConfigMap. If `nais-system/sts-overrides` is missing, Console shows an empty list. Nais API creates it on the first successful save with the label `nais.io/tenant-managed: "true"`. The API will not read or update an existing ConfigMap without that label.

Configure the STS authserver chart to use `configOverridesConfigMap: sts-overrides` in `nais-system`. The API locates the authserver by its overrides mount in that namespace, so the Helm release name can vary. Exactly one deployment may use this mount. The API writes the complete external issuer map under `authorizationServer.externalIssuers` in `data["config.yaml"]`:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: sts-overrides
  namespace: nais-system
  labels:
    nais.io/tenant-managed: "true"
data:
  config.yaml: |
    authorizationServer:
      externalIssuers:
        idporten:
          issuer: https://test.idporten.no
        identity:
          issuer: https://identity.internal
          discoveryUrl: https://identity.example.com/.well-known/openid-configuration
```

Each alias maps to an object with a required `issuer` URL and an optional `discoveryUrl`. Set a discovery URL if STS cannot reach the default discovery document through the issuer URL. Leave it blank in Console to use default discovery. If an existing override uses plain URL strings, convert each value to an object with an `issuer` key before opening it in Console.

A missing overrides file leaves the base STS settings in effect. A saved map replaces the base external issuers, and clearing the list writes `externalIssuers: {}`. STS reads the file at startup. The API requests a rolling restart of the selected environment's STS deployment after saving changed overrides. Saving an unchanged issuer map does not trigger a rollout. If the rollout cannot be started, Console reports that the settings were saved but not applied; apply them with an operator-managed rollout after checking the deployment and its configuration.

Changed issuer settings appear in the tenant activity log as **Feature settings updated**, even if the rollout cannot be started. The entry records the actor, environment, and changed issuer aliases with their previous and new issuer or discovery URLs when available. It does not expose malformed URLs from existing overrides.

Console does not change network policy. If egress is restricted, ensure the authserver can reach the endpoints it uses for discovery and token verification.
