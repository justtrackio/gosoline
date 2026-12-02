# AWS credentials

`credentials_provider` selects how Gosoline obtains AWS credentials:

| Value | Behavior |
|---|---|
| `default` (also unset or empty) | Existing selection: configured `profile`, then configured static credentials when `credentials.access_key_id` is set, then configured `assume_role`, then the default provider. |
| `profile` | Requires `profile`. Uses the AWS SDK's selected-profile resolution, including SSO and role settings defined by that profile. |
| `assume_role` | Requires `assume_role`. Uses the existing STS AssumeRole provider with source credentials from the SDK default chain. |
| `web_identity` | Requires `AWS_ROLE_ARN` and `AWS_WEB_IDENTITY_TOKEN_FILE`. Uses only STS AssumeRoleWithWebIdentity, without credential fallback. |

Unknown values and missing required inputs return errors. Explicit selection
ignores competing Gosoline settings, including inherited `profile`, `assume_role`,
and static credentials. It does not reject or remove those settings.
Programmatic `ClientConfig.LoadOptions` are applied last and can override the
configured provider. This is a deliberate override, not credential fallback.
Required inputs for the configured provider are still validated before custom
load options are applied.

The `default` provider preserves existing behavior. In ordinary builds its final
step uses the AWS SDK default credential chain. With the `integration` build tag,
that step instead uses Gosoline's static test credentials. Explicit providers
bypass those test credentials.

## Inheritance

Settings merge from lowest to highest priority:

1. `cloud.aws.defaults.credentials_provider`
2. `cloud.aws.defaults.clients.default.credentials_provider`
3. `cloud.aws.defaults.clients.<name>.credentials_provider`
4. `cloud.aws.<service>.clients.default.credentials_provider`
5. `cloud.aws.<service>.clients.<name>.credentials_provider`

The normal Gosoline configuration environment overrides apply afterward.
A more specific `default` or empty string resets inherited provider selection.
This can reactivate inherited profile or static credentials. An empty map does
not clear inherited fields.

For example, select web identity for all clients in a remote workload:

```yaml
cloud:
  aws:
    defaults:
      credentials_provider: web_identity
      endpoint: ""
```

Or select only clients named `geoip` across services:

```yaml
cloud.aws.defaults.clients.geoip.credentials_provider: web_identity
```

Or select one S3 client:

```yaml
cloud.aws.s3.clients.geoip.credentials_provider: web_identity
```

Local SSO can continue to use an existing `profile` with the selector unset.
Explicit profile selection is also available:

```yaml
cloud.aws.defaults.credentials_provider: profile
cloud.aws.defaults.profile: developer
```

LocalStack can continue to use configured static credentials with the selector
unset or set to `default`. Provider selection does not change service endpoints;
clear Gosoline's localhost endpoint when connecting to AWS.

## Web identity (IRSA)

The role ARN and token-file path come only from `AWS_ROLE_ARN` and
`AWS_WEB_IDENTITY_TOKEN_FILE`, typically injected into the pod by IRSA.
`AWS_ROLE_SESSION_NAME` is optional; otherwise the SDK generates a session name.
Every web-identity client in one process uses the same injected role and token.
Client selection does not create multiple workload identities or enable role
chaining.

Ambient static credentials, profiles, container credentials, and node credentials
cannot replace web identity. Token-file errors, invalid tokens, STS denial, and
refresh failures return errors without credential fallback. STS bootstrap uses
anonymous credentials because AssumeRoleWithWebIdentity needs no source
credentials. Standard AWS region, endpoint, and transport configuration still
applies; malformed shared configuration can still fail loading.
The target service endpoint is not copied into STS.

Missing environment inputs fail client construction. Token reads and STS calls
are lazy: successful client construction does not prove that IRSA or IAM
permissions work. The SDK reads the token file again at each refresh, supporting
projected token rotation. It validates tokens through STS, not local JWT parsing.

Clients use the existing SDK credentials cache, with
`credentials_cache.expiry_window` (default `5m`) and
`credentials_cache.expiry_window_jitter_frac` (default `0.1`). Refresh is
request-driven, with no background refresh loop. Direct callers of
`GetCredentialsProvider` must supply caching where needed, as for the existing
AssumeRole provider; the normal client factories handle it.

Provider selection is not an IAM policy or a sandbox for application code.
Do not log credentials, JWTs, or STS request bodies.

Downstream applications must upgrade Gosoline and opt into these settings.
Service-account configuration, IAM permissions, and templates that require
exported credentials are separate concerns. In particular, this setting cannot
fix a template that fails before the application starts.
