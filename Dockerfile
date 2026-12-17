FROM docker.io/library/golang:1.26 AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /chrony-status . \
    && CGO_ENABLED=0 go test ./...

FROM docker.io/library/debian:trixie-slim
# ca-certificates: NTS verifies upstream servers' certificates.
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends chrony ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY chrony.conf /etc/chrony/chrony.conf
# The status page, as _chrony, may rewrite the NTS sources (entrypoint.sh).
COPY --chown=_chrony:_chrony sources.d/ /etc/chrony/sources.d/
RUN chown _chrony:_chrony /etc/chrony/sources.d
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
COPY --from=build /chrony-status /usr/local/bin/chrony-status
EXPOSE 123/udp 80 443
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
