# Configuration and reverse proxy

[← Back to the README](../README.md)

- [Configuration](#configuration)
  - [Reverse proxy and HTTPS](#reverse-proxy-and-https)
  - [Serving under a sub-path](#serving-under-a-sub-path)

## Configuration

Configuration is through environment variables. There is no config file. Two settings also
have a command-line flag, which overrides the variable: `-addr` for `ADDR` and `-data` for
`DATA_DIR`. In a container, use the variables: the health check and commands run with
`docker exec` do not see the flags.

| Variable | Default | Purpose |
|---|---|---|
| `PUBLIC_URL` | unset | The URL users open, e.g. `https://status.example.com`. Used to build push URLs and the links in alerts, which have no link when it is unset. When it is `https`, it also sets the `Secure` cookie flag, and Noct refuses a login over plain `http`: see [Reverse proxy and HTTPS](#reverse-proxy-and-https). Set it behind a reverse proxy. It may have a path, e.g. `https://example.com/noct`: see [Serving under a sub-path](#serving-under-a-sub-path). |
| `TRUSTED_PROXIES` | unset | Comma-separated IPs or CIDRs of proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` headers are trusted. The login rate limit uses the first. The second tells Noct that a request came over `https`, which logging in needs when `PUBLIC_URL` is `https`. |
| `TZ` | `Asia/Bangkok` | Time zone for times in alert messages. |
| `ADDR` | `:8080` | Listen address. |
| `DATA_DIR` | `/data` in the image, `./data` otherwise | Directory of `monitor.db`. Noct creates the database with mode `0600`. |
| `DOCKER_HOST` | unset | Docker Engine API address: `tcp://host:port`, `http://host:port` (the same) or `unix:///path`. Turns on docker monitors, the Containers page and memory readings per container. |
| `DOCKER_AUTO_MONITOR` | `false` | `true`: Noct creates a docker monitor for each new container and deletes it once the container is gone. `project`: one monitor per Compose project instead. Applies until you change **Automatic monitors** on the Settings page, which then decides. See [Automatic monitors](docker.md#automatic-monitors). Needs `DOCKER_HOST`. |
| `RDAP_BOOTSTRAP_URL` | `https://data.iana.org/rdap/dns.json` | The list of registries for [Domain expiry](monitors.md#domain-expiry), for example a mirror of it. Must be `https` with a public address; `http` works only with a loopback IP address, for tests. |

Noct refuses to start if a value is invalid, for example a malformed `PUBLIC_URL` or
`DOCKER_AUTO_MONITOR=true` without `DOCKER_HOST`.

### Reverse proxy and HTTPS

Noct does not serve HTTPS itself. On a public server, put a reverse proxy with a
certificate in front of it:

1. Set `PUBLIC_URL` to the address that users open, for example
   `https://status.example.com`.
2. Make the proxy redirect `http` to `https`. Noct does not redirect. The `http` site must
   only redirect and never pass requests on to Noct: it could pass on an `X-Forwarded-Proto`
   header that the client made up.
3. Make the proxy send `X-Forwarded-For` and `X-Forwarded-Proto`. Put this in the `https`
   site only:

   | Proxy | Setting |
   |---|---|
   | Caddy | None: `reverse_proxy` sends both. |
   | nginx | `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;` and `proxy_set_header X-Forwarded-Proto $scheme;` |
   | Apache | `RequestHeader set X-Forwarded-Proto "https"` (needs `mod_headers`). `ProxyPass` sends the other. |

   If TLS ends before this proxy, for example at a CDN that connects to it over `http`, these
   settings are not enough: nginx's `$scheme` is then `http`. Make the last proxy pass on the
   header of the outer one, or set it to `https`, but only for requests that really reached
   the outer one over `https`.

4. Set `TRUSTED_PROXIES` to the address from which the proxy connects to Noct. For a proxy
   that runs on the Docker host itself, that address is normally the gateway of the
   container's network:

   ```bash
   docker inspect -f '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}' noct
   ```

   For a proxy in a container, use the subnet of the network it shares with Noct, for example
   `172.28.0.0/24`, and do not publish the port of Noct. Compose can choose another subnet
   when it creates the network again, and then nobody can log in. Pin it in `compose.yaml`:

   ```yaml
   networks:
     default:
       ipam:
         config: [{ subnet: 172.28.0.0/24 }]
   ```

   **Behind a CDN or a second proxy**, add its address ranges as well, as the provider
   publishes them, for example `TRUSTED_PROXIES=172.28.0.1,203.0.113.0/24`. Noct limits failed
   logins for each client address, and takes the right-most address in `X-Forwarded-For` that
   is not a trusted proxy. Without the ranges that address is the CDN's own, so all users
   share one limit, and a stranger who types wrong passwords can keep you from logging in.
   With them it is the address the CDN reports for the client. A request that goes around
   the CDN still counts under the address it really came from, because Noct trusts the
   header only as far as the chain of trusted proxies reaches.

5. If the proxy runs on the same host, publish the port only there, with
   `-p 127.0.0.1:8080:8080` (or that value under `ports` in Compose), so that nobody can go
   around the proxy.

Recreate the container to apply the changes.

With an `https` `PUBLIC_URL`, Noct refuses these requests with `403` unless they arrived over
`https`, because they can carry passwords or keys: login, creating the admin account, changing
the password, creating an API key, and exporting or importing settings. A request counts as `https` when it comes from an
address in `TRUSTED_PROXIES` and `X-Forwarded-Proto` is `https`. If the header has several
values, each must be `https`. From any other address the header is ignored, also from
`localhost`.

Everything else, such as `/metrics` and `/api/v1/healthz`, still answers over plain `http`.
Those requests can carry secrets too: the session or API key itself, and the passwords and
tokens in a monitor or a notification channel. Use `https` for them on any network that you
do not trust. A refusal also comes too late for the password in that request, which has
already crossed the network: if that network is not trusted, change the password.

If you cannot log in after setting `PUBLIC_URL`, the proxy does not send the header, or its
address is not in `TRUSTED_PROXIES`. The log has a line for a refused login, at most one a
minute for each address:

```bash
docker logs noct 2>&1 | grep 'refused a password'
```

`peer` is the address that the request came from. With `"trusted":false`, add it to
`TRUSTED_PROXIES` if it is your proxy. With `"trusted":true`, the proxy is known but sent the
wrong header: `x_forwarded_proto` is what it sent, empty if nothing.

Fix the proxy or `TRUSTED_PROXIES` and recreate the container. To get in before that, change
`https` to `http` in `PUBLIC_URL` and recreate the container. Noct then accepts a login over
plain `http` again, so change it back as soon as the proxy is right. No data is affected, and
checks and alerts go on in either case.

### Serving under a sub-path

To serve Noct at `https://example.com/noct`, set `PUBLIC_URL` to that URL and point the
reverse proxy's `/noct` at Noct. The proxy may strip the prefix or pass it through; Noct
accepts both. For Apache, in the `https` site only, because the header says that the request
came over `https`:

```apache
ProxyPass        /noct http://127.0.0.1:8080
ProxyPassReverse /noct http://127.0.0.1:8080
<Location "/noct">
    RequestHeader set X-Forwarded-Proto "https"
</Location>
```

Noct's icon is then at `/noct/favicon.ico`. `/favicon.ico` at the root of the host is not
passed to Noct, so it stays with whatever else you serve there.

The session cookie is then limited to `/noct/`, so the browser does not send it to other
sites on the host. That is the only isolation a shared host gives: a page from another
site on the same host can still call Noct's API as a logged-in admin who opens it. Use a
host name of its own for Noct unless you trust everything else served from that host.
