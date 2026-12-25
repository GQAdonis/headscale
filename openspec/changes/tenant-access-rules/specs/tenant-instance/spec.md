## ADDED Requirements

### Requirement: Access rules
A tenant with `spec.access` SHALL let each person's devices reach only that person's own devices and what the setting lists. A tenant without it SHALL behave as before.

#### Scenario: Empty setting
- **WHEN** `spec.access` is set and empty
- **THEN** each person reaches their own devices, devices joined with a key or a command reach each other, and nothing else is reachable

#### Scenario: Administrator and share
- **WHEN** `spec.access` names an administrator, and a share for another person
- **THEN** the administrator reaches every device, and the other person reaches the shared devices but not the reverse

#### Scenario: Rule changed
- **WHEN** a person is added to or removed from the rules
- **THEN** the change takes effect without a restart

#### Scenario: Sign-in without rules
- **WHEN** `spec.signIn` is set and `spec.access` is not
- **THEN** `AccessRulesReady` is False with reason `AccessUnrestricted` and `Ready` is unchanged

#### Scenario: Rules refused
- **WHEN** the instance does not accept the rules
- **THEN** the previous rules stay in force, `AccessRulesReady` is False with the reason and `Ready` is unchanged

### Requirement: People in access rules
The operator SHALL identify a person by the identity of the account whose verified email address the rules name. A username MUST NOT give access.

#### Scenario: Administrator's address as username
- **WHEN** somebody joins whose username is the email address of an administrator who has not signed in yet
- **THEN** they reach only their own devices

#### Scenario: Tenant's name as username
- **WHEN** somebody joins whose username is the tenant's name
- **THEN** they do not reach the tenant's devices, shares of those devices are off, and `AccessRulesReady` says why
