# Security policy

## Supported versions

While Noct is below version 1.0, only the
[latest release](https://github.com/FlukeJirayu/NOCT/releases/latest) gets security fixes.
Fixes are not backported. Upgrade as described in the [install guide](guide/install.md#upgrade).

## Report a vulnerability

Do not open a public issue, pull request or discussion for a vulnerability.

1. Open the [Security tab](https://github.com/FlukeJirayu/NOCT/security) of the repository.
2. Select **Report a vulnerability**. Only you and the maintainers can read the report.

Include:

- the Noct version, from the `listening` line in the log or from `/api/v1/healthz`;
- how you run it: image or binary, reverse proxy, and the environment variables that matter;
- the steps to reproduce the problem, or a proof of concept;
- what an attacker gains, and what access they need first.

Remove passwords, tokens, API keys and private host names from logs and screenshots. Test
only on an installation that you own.

## What to expect

A small volunteer team maintains Noct and answers on a best-effort basis, without a
guaranteed response time. The maintainers discuss the report with you in the advisory. If
they confirm the problem, they fix it in a new release and publish the advisory. Tell them
there if you want to be credited.

## Scope

In scope: the code in this repository, the published binaries and the image
`ghcr.io/flukejirayu/noct`.

The [security model](guide/security.md#security-model) in the guide describes what Noct protects
and what it does by design. For example, the admin can make the server probe its own
network, and notification secrets are stored in plaintext in the database. Those two are
not vulnerabilities. A way around a protection listed there is.

Report a problem in a dependency to that project first. Report it here too if it affects
Noct.
