# Policy patterns

Short, complete examples. Combine the blocks you need into one document. Run `policy check` on the result.

## Allow everything

```json
{}
```

## Groups, and members reaching servers on chosen ports

```json
{
  "groups": {
    "group:eng": ["alice@", "bob@"]
  },
  "tagOwners": {
    "tag:server": ["group:eng"]
  },
  "acls": [
    { "action": "accept", "src": ["group:eng"], "dst": ["tag:server:22,443"] },
    { "action": "accept", "src": ["autogroup:member"], "dst": ["autogroup:self:*"] }
  ]
}
```

- User names end in `@`. `autogroup:member` is every user-owned device; `autogroup:self` is the same user's own devices.
- `tagOwners` lists who may apply a tag. From 0.30 the owners must be listed there directly.

## Grants

Grants are the newer form of `acls`. Use one or the other for a given rule.

```json
{
  "grants": [
    { "src": ["group:eng"], "dst": ["tag:server"], "ip": ["tcp:443", "tcp:22"] }
  ]
}
```

## Approve routes and exit nodes automatically

```json
{
  "autoApprovers": {
    "routes": { "10.20.0.0/24": ["tag:router"] },
    "exitNode": ["tag:exit"]
  }
}
```

A route advertised by a node carrying the tag is approved without an administrator. From 0.30 an auto-approved route is
removed again when the node stops advertising it.

## Reach a subnet behind a router

```json
{
  "acls": [
    { "action": "accept", "src": ["group:eng"], "dst": ["10.20.0.0/24:*"] }
  ]
}
```

## Use an exit node

```json
{
  "acls": [
    { "action": "accept", "src": ["group:eng"], "dst": ["autogroup:internet:*"] }
  ]
}
```

## SSH

```json
{
  "ssh": [
    {
      "action": "accept",
      "src": ["group:eng"],
      "dst": ["tag:server"],
      "users": ["ubuntu", "root"]
    },
    {
      "action": "check",
      "src": ["autogroup:member"],
      "dst": ["autogroup:self"],
      "users": ["autogroup:nonroot"]
    }
  ]
}
```

`check` makes the user re-authenticate. The destination must run Tailscale SSH (`tailscale set --ssh`).

## Tests

```json
{
  "tests": [
    { "src": "alice@", "accept": ["tag:server:443"], "deny": ["tag:db:5432"] }
  ]
}
```

`policy check` fails when a test does not hold. Write one for each rule whose loss or widening would matter.
