# Security policy

RelayCtl stores privileged upstream credentials and can execute allowlisted
management operations. Treat every deployment as security-sensitive.

## Supported versions

| Version | Security updates |
| --- | --- |
| 1.0.x | Supported |
| Earlier versions | Not supported |

The newest patch release in a supported line is the only version that receives
security fixes. Support policy may change in a future major or minor release.

## Report a vulnerability

Do not open a public issue for a suspected vulnerability. Use
[GitHub private vulnerability reporting](https://github.com/Sen62455/relayctl/security/advisories/new)
and include the affected version, deployment mode, reproduction steps, impact,
and any proposed mitigation. Remove real administrator keys, database URLs,
session cookies, and personal data from evidence.

You should receive an acknowledgement within three business days. Triage,
remediation, disclosure timing, and credit will be coordinated through the
private advisory. Response targets are goals rather than a warranty.

If a live credential may have been exposed, rotate or revoke it immediately,
invalidate affected RelayCtl sessions and API clients, preserve audit evidence,
and then submit the private report. Do not wait for project triage before
containing an active secret exposure.

## Deployment baseline

- Keep the API and PostgreSQL off the public Internet.
- Use TLS, secure cookies, exact allowed origins, and narrowly scoped trusted
  proxy CIDRs for every non-loopback deployment.
- Preserve and protect `APIM_MASTER_KEY`; never commit it or deployment env
  files.
- Remove bootstrap credentials after first login and require approval for
  privileged upstream changes.
- Verify release checksums, back up PostgreSQL, and complete a restore drill
  before upgrading.

See the [English deployment guide](docs/deployment.md) or
[中文部署指南](docs/deployment.zh-CN.md) for the full production baseline.
