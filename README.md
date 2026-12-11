# chrony-status

A container image for a LAN time server: [chrony](https://chrony-project.org/),
serving NTP and NTS, beside a status page that shows the current time and
chrony's state.

The page shows:

- **Where to point clients:** the server's own IP addresses, read from its
  network interfaces (loopback and link-local ones left out).
- **The time, as chrony has it.** The clock is anchored to the server, not the
  viewer's device: the page samples `/api/time` and allows for the network
  delay. It also says how far the viewer's own clock is off.
- **Tracking:** the reference and stratum, the system clock's offset, the root
  delay and dispersion, the frequency error, and the leap status.
- **Sources:** each upstream server's state, reachability over its last eight
  polls, offset, and whether it's authenticated with NTS.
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
  (Cloudflare, Netnod, PTB and time.nl) and the Debian pool beside them.
  chrony uses the pool only while it agrees with an NTS source it can reach
  (its default `authselectmode mix`). It serves private networks, and with no
  NTS source reachable it keeps serving the local clock at stratum 10. Mount
  your own over it, but keep its `confdir /run/chrony-status` line: that's
  how the entrypoint turns NTS on.
- **Addresses:** the page lists the container's interface addresses, which
  are the right ones when it has its own address on the LAN (a macvlan or
  ipvlan network, or `--network host`). Behind published ports, as above,
  those are podman's internal addresses, so set `ADDRESSES` to the host's
  instead, comma-separated: `-e ADDRESSES=192.168.1.10,2001:db8::10`.
- If either chronyd or the status page exits, the container exits, so a
  restart policy brings both back.

The status page alone is `chrony-status`; `chrony-status -help` lists its
flags. It reads chronyd with `chronyc`, so it needs access to chronyd's
command socket: run it as root or chrony's user.

## API

- `GET /api/status`: everything the page shows, as JSON, refreshed every five
  seconds. `addresses` lists the server's addresses.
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
