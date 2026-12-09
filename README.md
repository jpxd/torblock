# TorBlock

TorBlock is a [Traefik](https://traefik.io) middleware plugin that blocks (or tags) requests from [Tor](https://www.torproject.org) exit nodes. It downloads the Tor Project's list of exit node addresses and refreshes it periodically.

Tested with Traefik v3.8 (both plugin runtimes) and v2.11.

## Usage

Static configuration:

```yaml
experimental:
  plugins:
    torblock:
      moduleName: github.com/jpxd/torblock
      version: v0.2.0
```

Dynamic configuration:

```yaml
http:
  middlewares:
    torblock:
      plugin:
        torblock:
          enabled: true
```

Or with Docker labels:

```yaml
- traefik.http.middlewares.torblock.plugin.torblock.enabled=true
- traefik.http.routers.my-router.middlewares=torblock
```

## Options

| Option | Default | Description |
|---|---|---|
| `enabled` | `true` | Set to `false` to let all requests pass. |
| `addressListURL` | `https://check.torproject.org/torbulkexitlist` | List of addresses to block. Any text list of IPv4/IPv6 addresses works, including the older `https://check.torproject.org/exit-addresses`. |
| `updateIntervalSeconds` | `3600` | How often the list is downloaded (minimum 60). |
| `mode` | `block` | `block` answers `403 Forbidden`. `tag` passes the request on with the header `X-Tor-Exit: true`, so your application can decide (for example: allow reading, require a login to post). |
| `trustedProxies` | none | IPs or CIDR ranges of your reverse proxies or CDN, see below. |

### Behind a proxy or CDN

By default the plugin checks the address of the connection to Traefik. If Traefik runs behind a load balancer or CDN (such as Cloudflare), that is the proxy's address. List the proxies in `trustedProxies`: the client address is then taken from `X-Forwarded-For`, skipping trusted proxies from the right. Headers from other peers are ignored, so they cannot be spoofed.

Traefik removes `X-Forwarded-For` from untrusted peers before middlewares run, so also add the proxies to the entry point's [`forwardedHeaders.trustedIPs`](https://doc.traefik.io/traefik/routing/entrypoints/#forwarded-headers).

```yaml
trustedProxies:
  - 173.245.48.0/20
  - 103.21.244.0/22
  # ...
```

## Notes

- The list is shared by all routers using the same URL and interval, and downloaded once per interval. A failed download keeps the previous list.
- Until the first download succeeds (retried every minute), no request is blocked.
- The Tor Project publishes no list of IPv6 exit addresses, so Tor exits connecting over IPv6 are not detected unless your list contains them.
- In `tag` mode, an `X-Tor-Exit` header sent by the client is always removed.
- Each distinct URL and interval keeps its own update loop until Traefik restarts, so changing them often leaves old loops running.
- Logs go to stdout (Traefik v3 shows them at `log.level=DEBUG`); errors go to stderr.

## Development

```sh
make             # lint, tests, tests with Yaegi (the interpreter Traefik uses)
make integration # runs Traefik with the plugin in Docker and tests it
```

The integration test starts Traefik v3.8 (with both plugin runtimes) and v2.11, all loading the plugin from this directory, plus a server with a mock exit list and client containers with fixed IP addresses: one on the list, one not, and one trusted proxy. See [`test/integration`](test/integration).

[`examples/docker-compose.yml`](examples/docker-compose.yml) runs Traefik with the plugin in local mode.
