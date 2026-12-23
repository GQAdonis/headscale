## ADDED Requirements

### Requirement: Sign-in with an account
A tenant with `spec.signIn` SHALL let people whose verified email address is on its allowed list join devices by signing in at its OpenID Connect service. The client secret MUST NOT appear in the Tenant, the ConfigMap, status or logs.

#### Scenario: Default service
- **WHEN** `spec.signIn` has a client ID and allowed emails, and names no issuer
- **THEN** the instance uses `--default-sign-in-issuer`, requires verified addresses and PKCE, and reads the secret from a file

#### Scenario: Open list refused
- **WHEN** `spec.signIn` has no allowed emails and no allowed domains, or has both
- **THEN** the API server refuses the Tenant and says why

#### Scenario: Sign-in problem
- **WHEN** the service is down, is refused, or the secret is missing
- **THEN** `SignInReady` is False with the reason, `Ready` is unchanged and joined devices stay connected

#### Scenario: Started during an outage
- **WHEN** the instance started while its service was unreachable and the service answers again
- **THEN** the operator restarts the instance and sign-in works without manual repair

### Requirement: Sign-in service check
The operator SHALL use a new sign-in service only after checking it, and SHALL keep the previous one until then.

#### Scenario: New service fails
- **WHEN** `spec.signIn` names another service and its check fails
- **THEN** the instance keeps the previous service, and `status.signIn` shows it

#### Scenario: Internal address
- **WHEN** the service's name resolves to a private, link-local or otherwise non-public address, or it redirects
- **THEN** the operator makes no connection to that address and reports `SignInServiceRefused`
