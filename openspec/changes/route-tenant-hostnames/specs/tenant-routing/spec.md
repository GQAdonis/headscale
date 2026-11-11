# Spec Delta: tenant-routing

## Purpose

Routes each tenant hostname under `know-me.tools` over TLS to that tenant's headscale instance, including the Tailscale control-protocol upgrade, without ever reaching another tenant.

## ADDED Requirements

### Requirement: Per-tenant route
For each Tenant the system SHALL create exactly one route in `tenant-<name>` that matches hostname `<name>.know-me.tools` and forwards to that tenant's headscale Service.

#### Scenario: Route created
- **WHEN** Tenant `alpha` is reconciled
- **THEN** an HTTPRoute in `tenant-alpha` exists with hostname `alpha.know-me.tools` and a backend of alpha's Service, attached to the shared Gateway

### Requirement: Control protocol upgrade passes through
Requests to `/ts2021` carrying `Upgrade: tailscale-control-protocol` SHALL be upgraded end to end to the tenant instance, so a stock Tailscale client can register through the Gateway.

#### Scenario: Client registers through the Gateway
- **WHEN** a tailscale client runs `tailscale up --login-server https://alpha.know-me.tools` with alpha's pre-auth key
- **THEN** the client registers and appears as online in alpha's `/api/v1/node`

#### Scenario: Upgrade unsupported
- **WHEN** the routing layer cannot forward the `tailscale-control-protocol` upgrade
- **THEN** the change is reported BLOCKED to the operator and no alternative ingress controller is deployed without operator approval

### Requirement: Wildcard TLS for tenant hostnames
The Gateway SHALL terminate TLS for `*.know-me.tools` with a certificate issued by cert-manager; the dev overlay SHALL use a self-signed CA issuer.

#### Scenario: Dev TLS
- **WHEN** a client that trusts the dev CA connects to `https://alpha.know-me.tools`
- **THEN** the TLS handshake succeeds with a certificate valid for `alpha.know-me.tools`

### Requirement: Production issuer template
`deploy/` SHALL include a DNS-01 ClusterIssuer template for the wildcard certificate that references credentials by Secret name only and contains no provider credentials.

#### Scenario: Template renders without credentials
- **WHEN** the production gateway kustomization is built
- **THEN** it renders a DNS-01 ClusterIssuer and contains no Secret data

### Requirement: Host isolation
A request SHALL reach only the instance of the tenant named by its Host; a Host that matches no Tenant MUST NOT reach any tenant instance.

#### Scenario: Correct backend per host
- **WHEN** `GET /health` is sent to `alpha.know-me.tools` and to `bravo.know-me.tools`
- **THEN** each is answered by its own tenant instance

#### Scenario: Unknown host
- **WHEN** a request is sent with Host `nosuch.know-me.tools`
- **THEN** the Gateway returns 404 and no tenant backend receives it

### Requirement: Only tenant namespaces attach routes
The shared Gateway SHALL accept routes only from namespaces labelled as tenant namespaces by the operator, and no route SHALL claim a reserved hostname such as `derp.know-me.tools`.

#### Scenario: Route from a non-tenant namespace
- **WHEN** an HTTPRoute for `alpha.know-me.tools` is created in a namespace without the tenant label
- **THEN** the Gateway does not attach it and traffic to `alpha.know-me.tools` still reaches alpha's instance

#### Scenario: Reserved host not routed
- **WHEN** the Gateway's attached routes are listed
- **THEN** none has hostname `derp.know-me.tools`
