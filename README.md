# chrony-status

A container image for a LAN time server: [chrony](https://chrony-project.org/),
serving NTP and NTS, beside a status page that shows the current time and
chrony's state.

The page shows:

- **The time, as chrony has it.** The clock is anchored to the server, not the
  viewer's device: the page samples `/api/time` and allows for the network
  delay. It also says how far the viewer's own clock is off.
- **Tracking:** the reference and stratum, the system clock's offset, the root
  delay and dispersion, the frequency error, and the leap status.
- **Sources:** each upstream server's state, reachability over its last eight
  polls, offset, and whether it's authenticated with NTS. For a source
  chrony doesn't use, it says why: unreachable, its NTS key exchange
  failing (its certificate's CA not trusted, its name not in the
  certificate, out of date, or the exchange broken off), its NTS cookies
  refused, unsynchronised itself, a falseticker, following this server
  (orphan mode's leader among them), or waiting for a required source.
  While chrony has no source selected, it gives chrony's last reason.
- **Serving:** requests answered, NTS key exchanges and authenticated
  requests, and the clients chrony has seen.

It follows the browser's light or dark preference, works on phones, and makes
no external requests.

## Running it

```sh
podman run -d --name time \
    -p 123:123/udp -p 4460:4460 -p 80:80 -p 443:443 \
    -v /etc/lego/certificates:/certs:ro \
    -e TLS_CERT=/certs/example.com.crt -e TLS_KEY=/certs/example.com.key \
    ghcr.io/wrouesnel/chrony-status:latest
```

- **chronyd** runs with `-x`: it serves time without setting the host's clock,
  which a container couldn't anyway. It tracks its offset from upstream, and
  serves corrected time.
- **TLS:** given `TLS_CERT` (with its chain) and `TLS_KEY`, the entrypoint
  copies them where chrony's user can read them, so the originals can stay
  root-only. chronyd then serves **NTS** (key exchange on TCP 4460), and the
  status page serves HTTPS on 443, redirecting plain HTTP on 80. The copies
  are taken at start, so restart the container when the certificate is
  renewed. Without them, the page is plain HTTP on 80 and NTS is off.
- **Config:** the image's `/etc/chrony/chrony.conf` uses NTS sources
  (Cloudflare, Netnod, PTB and time.nl, in `/etc/chrony/sources.d/nts.sources`)
  and the Debian pool beside them. chrony uses the pool only while it agrees
  with an NTS source it can reach (its default `authselectmode mix`, which
  makes every NTS source required while there are plain ones too). It
  serves private networks, and with no NTS source reachable it keeps
  serving the local clock at stratum 10. Mount your own over it, but keep
  its `confdir /run/chrony-status` line: that's how the entrypoint turns NTS
  on.
- **`authselectmode`:** under `mix`, a plain source waits for an NTS one. If
  your NTS sources are less dependable than your plain ones (NTS between
  your own servers, beside a plain upstream such as a domain controller),
  set `authselectmode ignore` or `prefer`, or the plain upstream serves
  nothing while the NTS sources' key exchanges fail. The page says when a
  source waits like this.
- **NTS retries:** after an NTS key exchange fails at TLS (a certificate
  not trusted yet, or not valid yet as the clock was wrong at boot),
  chronyd waits 17 minutes before trying again, doubling to 6 days. The
  status page looks every 2 minutes for an NTS source with no keys whose
  exchange would work now, and gives it a fresh start: it removes it from
  its `sources.d` file, has chronyd reload, and puts it back. It can do so
  only for sources in a directory it may write (`-nts-retry-dir`), which
  the image's `/etc/chrony/sources.d` is.
- If either chronyd or the status page exits, the container exits, so a
  restart policy brings both back.

The status page alone is `chrony-status`; `chrony-status -help` lists its
flags. It reads chronyd with `chronyc`, so it needs access to chronyd's
command socket: run it as root or chrony's user. To say why an NTS key
exchange fails, it reads chronyd's log, given `-journal-unit chrony.service`
(the journal) or `-chronyd-log FILE` (chronyd's `-l`); without one, it says
the rest. In the image, chronyd logs to the container's output, so it
doesn't.

## Probing a server

`chrony-status probe SERVER` queries a time server as a client would: NTP
on UDP 123, from a port of its own, so chronyd's is untouched. It gives the
server's stratum, reference, offset and delay, or says that it refused
(kiss-o'-death) or has no time to give. With `-nts`, it also tries the NTS
key exchange on TCP 4460, checking the certificate against the system's CAs
and the server's name as chronyd does. It exits 1 unless a query got usable
time and the key exchange, if tried, worked.

```sh
podman exec time chrony-status probe -nts time.cloudflare.com
```

## API

- `GET /api/status`: everything the page shows, as JSON, refreshed every five
  seconds. Each source has a `health` (`ok`, `warn` or `bad`) and `why`.
- `GET /api/time`: `{"time": <Unix seconds>, "known": <bool>}`, chrony's
  current time, answered immediately. `known` is false until chronyd first
  answers.

## Images

GitHub Actions builds the image and publishes it to
`ghcr.io/wrouesnel/chrony-status`:

- `:main` and `:sha-<commit>` for each push to main;
- `:X.Y.Z`, `:X.Y` and `:latest` for each `vX.Y.Z` tag.

Pull requests are built but not published.

## Building

```sh
podman build -t chrony-status .
```

The build runs the tests. To run them alone: `go test ./...`.

## License

MIT.
