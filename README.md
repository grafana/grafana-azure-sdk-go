# github.com/grafana/grafana-azure-sdk-go

SDK for integration of Grafana datasources with Azure services.

## Packages

### azsettings

Common Azure configuration. Can be read from either the environment variables of the Grafana instance (if supplied to the plugin) or from the context supplied to the plugin (if available).

This can be achieved by making use of `ReadSettings` which will determine the settings based on the available context.

**Note:** If the plugin context contains any Azure related variable then it will be used in place of any environment variables present.

### azcredentials

The built-in `AzureCredentials`:

- `AadCurrentUserCredentials`
- `AzureManagedIdentityCredentials`
- `AzureWorkloadIdentityCredentials`
- `AzureClientSecretCredentials`
- `AzureClientCertificateCredentials`
- `AzureClientSecretOboCredentials`

### azhttpclient

Azure authentication middleware for Grafana Plugin SDK `httpclient`.

#### Usage

```go
// Initialize the authentication options
authOpts := azhttpclient.NewAuthOptions(azureSettings)

// Configure instance-level scopes
authOpts.Scopes([]string{"https://datasource.example.org/.default"})

// Optionally, register custom token providers
authOpts.AddTokenProvider("custom-auth-type", func (...) (aztokenprovider.AzureTokenProvider, error) {
    return NewCustomTokenProvider(...), nil
})

// Configure the client
clientOpts := httpclient.Options{}
azhttpclient.AddAzureAuthentication(&clientOpts, authOpts, credentials)

httpClient, err := httpclient.NewProvider().New(clientOpts)
```

#### Endpoints

The Azure authentication middleware supports specifying a list of allowed endpoints for HTTP requests.

This logic is currently utilised in the Azure Data Explorer data source which also supports user-specified endpoints in addition to the default endpoints.

Endpoints can be specified as URLs with or without ports. A scheme is required in the URL. If no port is specified the scheme must be one of `http` or `https` which will default the port to `80` or `443` respectively.

Wildcards can also be specified in the URL and they can be nested. A prefix wildcard can be used e.g. `https://*.kusto.windows.net`. This will match any address with the suffix `kusto.windows.net` (but note that it will not match `https://kusto.windows.net` as prefix path segments are expected) and the `https` scheme. A nested wildcard endpoint can also be used e.g. `https://test.*.windows.net` which will much any value in the wildcard position (but note that it will only match a single path segment rather than multiple). Finally, prefix and nested wildcards can be mixed e.g. `https://*.test.*.windows.net` which will match endpoints like `https://one.two.three.test.any.windows.net`.

### azusercontext

Context object `CurrentUserContext` of the currently signed-in Grafana user which can be passed
via context between business layers.

Used by token provider to get information about the current user for user identity authentication.

Read/write functions:

- `context = azusercontext.WithCurrentUser(context, currentUser)` extends given context with information about the current user.
- `currentUser = azusercontext.GetCurrentUser(context)` extracts current user from the given context

Helper functions for datasource requests:

- `WithUserFromQueryReq` extracts current user from query request and adds to context.
- `WithUserFromResourceReq` extracts current user from resource call and adds to context.
- `WithUserFromHealthCheckReq` extracts current from health check request and adds to context.

### aztokenprovider

### util

- `maputil`

## Live Azure current-user integration test

`TestAzureIntegrationCurrentUserOBO` exercises the SDK's current-user on-behalf-of (OBO)
exchange against public-cloud Entra ID. It verifies that ARM lists the expected subscription
for both successful exchanges, and that the rejected exchange returns `AADSTS240002` with
the SDK's app-specific login scope hint. It does not test Grafana's sign-in or forwarding.

Use an IAM-approved non-production tenant, test user, and two app registrations: one with
implicit/hybrid ID-token issuance disabled, and a legacy control with it enabled. Set up
user-delegated ARM consent and give the user access to the expected test subscription. Using
an approved interactive sign-in flow, acquire fresh assertions for each case before running:

| Case | Assertions to supply |
| --- | --- |
| `app_access_token_implicit_off` | Request the disabled app's own delegated scope (for example `<client-id>/.default`) and `openid`. Supply both the app-audience access token and the paired ID token. |
| `id_token_fallback_implicit_on` | Supply only the ID token for the legacy app. |
| `id_token_fallback_implicit_off` | Supply only the ID token from a separate sign-in for the disabled app. Use an approved flow that can issue it without implicit/hybrid, such as authorization code; the intended rejection is at OBO, not sign-in. |

No sign-in, password, or ROPC automation is included. Create the fixture in a private
directory outside the checkout (on Unix, use `umask 077` before creating it and ensure the
file is mode `0600`). Fill it in using a trusted local method that does not record the values
in shell history, logs, or artifacts. Use the **secret values**, not the secret IDs.

```json
{
  "tenantId": "<test tenant UUID>",
  "expectedSubscriptionId": "<test subscription UUID>",
  "implicitOff": {"clientId": "<disabled app UUID>", "clientSecret": "<secret value>"},
  "implicitOn": {"clientId": "<legacy app UUID>", "clientSecret": "<secret value>"},
  "implicitOffAccessToken": "<app-audience delegated access token>",
  "implicitOffPairedIdToken": "<ID token paired with the access token>",
  "implicitOnFallbackIdToken": "<legacy app ID token>",
  "implicitOffFallbackIdToken": "<disabled app ID token>"
}
```

Set only the **file path** in the environment and run the test without result caching:

```sh
AZURE_INTEGRATION_CONFIG_FILE=/path/to/private/fixture.json \
  go test -tags azureintegration -count=1 -v ./aztokenprovider -run '^TestAzureIntegrationCurrentUserOBO$'
```

Without the build tag, the live test is excluded. With the tag but without the environment
variable, it skips; a set variable (even empty) requires a valid fixture for all three cases
before any Azure requests. The test preflights token shape, audience, tenant, and lifetime;
Entra validates the assertions and secrets. It uses direct HTTPS to Entra and ARM, with no
proxy or redirects. Do not enable external HTTP tracing or capture authenticated traffic.
Remove the fixture after use. No live CI job is configured.

## License

[Apache 2.0 License](https://github.com/grafana/azure-sdk-go/blob/master/LICENSE)
