# Security

[← Back to the README](../README.md)

- [Security model](#security-model)
  - [Ping in containers](#ping-in-containers)

## Security model

- **One admin.** Noct has a single admin user. The browser authenticates with an
  `HttpOnly`, `SameSite=Lax` session cookie.
- **What is public.** Without a login or key, Noct answers only the web UI's own files, login and
  setup, `/api/v1/healthz`, push URLs, which hold a token, and the
  [status page](status-page.md#public-status-page) once you turn it on.
- **CSRF protection.** Every cookie-authenticated write must carry the
  `X-Requested-With` header. Cross-site forms cannot set that header.
- **Setup token.** While no user exists, setup needs a random token that Noct writes to
  its log at startup and keeps only in memory. Wrong tokens count toward the login rate
  limit. `POST /api/v1/auth/setup` takes it as `setupToken`.
- **Login rate limit.** Failed logins are limited per client: a burst of 5, then 1 every
  12 s. A client is one IPv4 address or one IPv6 /64 network. A wrong current password on
  password change counts toward the same limit. Attempts still being checked count too, so
  a client can have at most 5 in progress.
- **Request limits.** API request bodies may be at most 1 MiB (`413` above that), and a
  request must arrive in full within 30 s.
- **Revocation.** Logout, password change and key revocation also close the SSE and log
  streams opened with that credential, not only future requests.
- **Secrets on disk.** Notification secrets (bot tokens, SMTP passwords, webhook keys,
  ntfy topics, tokens and passwords)
  are stored in plaintext in `monitor.db`, so protect that file, which is created with
  mode `0600`. The API returns these after they are saved only in an export with
  `secrets=true`, and hides other secrets, such as push tokens, from a read-only API key.
- **Private targets are allowed.** Monitors may point at private and loopback addresses,
  since checking the LAN is the point of self-hosting. Anyone with the admin login can
  make the server probe its own network.

Changing or resetting the password does not revoke API keys. After a compromise, revoke
the keys as well.

### Ping in containers

Ping uses unprivileged ICMP (`SOCK_DGRAM`), so the image needs no `CAP_NET_RAW`. Docker
allows this by default through `net.ipv4.ping_group_range`. If the host has disabled
it, run the container with `--sysctl net.ipv4.ping_group_range="0 2147483647"`.
