# STS feature configuration

Tenant admins can manage issuers in **Console → Admin → Features → Security Token Service (STS)**. Settings are saved separately for each environment. Saving them does not change token exchange until STS is updated to read them.

Deploy the `console-backend-rbac` chart to each workload cluster to grant Nais API the required permissions. The chart does not create the ConfigMap. If `nais-system/sts-feature-config` is missing, Console shows an empty list. Nais API creates it on the first successful save and updates it on subsequent saves. The API sets the label `nais.io/tenant-managed: "true"` on creation and refuses to read or update an existing ConfigMap without that label. Keep it out of deployment manifests: Console owns the issuer data.

The `external-subject-token-issuers` key contains a JSON object mapping aliases to exact HTTPS issuer URLs. Clearing the list saves `{}`. For example:

```json
{
	"ansattporten": "https://test.ansattporten.no",
	"idporten": "https://test.idporten.no",
	"maskinporten": "https://test.maskinporten.no/",
	"oidc-mock": "https://oidc-mock.dev.ks-digital.cloud.nais.io:443/oidc-provider-mock/"
}
```
