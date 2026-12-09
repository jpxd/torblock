# TorBlock

TorBlock is a [Traefik](https://traefik.io) middleware plugin which blocks requests coming from the Tor network.

The public list of Tor exit nodes (`https://check.torproject.org/exit-addresses` by default) is downloaded
when the middleware is first created, then refreshed periodically in the background. Requests whose
source address is in the list get a `403 Forbidden`.

Forked from [jpxd/torblock](https://github.com/jpxd/torblock), with these changes:

- **One list per configuration, not per middleware instance.** Traefik re-creates middlewares on every
  dynamic configuration change (e.g. each container start/stop with the Docker provider). The original
  plugin downloaded the list again and leaked a new update goroutine each time.
- **IPv6** addresses are supported, and IPv4-mapped IPv6 addresses (`::ffff:1.2.3.4`) are matched as IPv4.
- **Safer updates:** a failed download, a non-200 answer or a list without any address keeps the previous
  list. The response body is closed and its size capped.
- Lists in the "one address per line" format (e.g. `https://check.torproject.org/torbulkexitlist`) work too.
- Normal activity is logged on stdout (no more `ERR` lines in the Traefik logs).

Requirements: Traefik v3 (tested with v3.8). It should also work on v2.

## How the client address is determined

Only the TCP peer address (`RemoteAddr`) is checked. `X-Forwarded-For` and similar headers are **ignored**,
because a client can forge them. This means:

- it works when Traefik is directly exposed to the Internet;
- it does **not** work behind a CDN or another reverse proxy: the address checked would be the proxy's.

If no list can be downloaded at startup, nothing is blocked until the next successful update.

## Configuration

| Option                  | Default                                       | Description                                      |
|-------------------------|-----------------------------------------------|--------------------------------------------------|
| `enabled`               | `true`                                        | `false` lets every request through               |
| `addressListURL`        | `https://check.torproject.org/exit-addresses` | `http(s)` URL of the list to download            |
| `updateIntervalSeconds` | `3600`                                        | Refresh interval, at least `60`                  |

Any IPv4/IPv6 address found as a whitespace-separated token in the downloaded file is blocked. Lines starting
with `#` are ignored.

### Static configuration

The Traefik plugin catalog does not list forks, so this plugin is loaded as a
[local plugin](https://doc.traefik.io/traefik/plugins/): the source code must be available inside the Traefik
container under `/plugins-local/src/<moduleName>`.

```yaml
# traefik.yml
experimental:
  localPlugins:
    torblock:
      moduleName: github.com/orthomatique/torblock
```

```yaml
# docker compose: Traefik service
volumes:
  - ./torblock:/plugins-local/src/github.com/orthomatique/torblock:ro
```

### Dynamic configuration

```yaml
http:
  middlewares:
    torblock:
      plugin:
        torblock:
          enabled: true
          updateIntervalSeconds: 3600
```

To protect every router of an entry point:

```yaml
# traefik.yml
entryPoints:
  websecure:
    address: ":443"
    http:
      middlewares:
        - torblock@file
```

Or with Docker labels:

```yaml
labels:
  - traefik.http.middlewares.block-tor.plugin.torblock.enabled=true
  - traefik.http.routers.my-router.middlewares=block-tor@docker
```

## Development

```shell
make test        # go test with the race detector
make yaegi_test  # tests run with Yaegi, the interpreter Traefik uses for plugins
make lint        # golangci-lint v2
```

`examples/docker-compose.yml` starts Traefik with the plugin loaded from this directory, in front of `whoami`.
