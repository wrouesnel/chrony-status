#!/bin/bash
# Runs chronyd and the status page, and stops the container when either
# exits, so whatever runs it restarts both. Exiting is enough: when a
# container's first process exits, the rest are killed with it. (Signalling
# chronyd from here isn't: once it has dropped to _chrony, the kernel may
# refuse.)
#
# Given TLS_CERT and TLS_KEY, it copies them where _chrony can read them, and
# has chronyd serve NTS with them as well as the status page HTTPS. chrony.conf
# picks that up with "confdir /run/chrony-status". The copies are taken at
# start, so restart the container when the certificate is renewed.
#
# The status page may rewrite /etc/chrony/sources.d, chrony.conf's sourcedir:
# it gives an NTS source there a fresh start once its key exchange would
# work, rather than wait out chronyd's backoff of up to 6 days.
#
# chronyd starts as root to bind port 123, then drops to _chrony. The status
# page runs as _chrony, which may use chronyd's command socket, with only
# the capability to bind ports 80 and 443.
set -eu

conf=/run/chrony-status
install -d -o root -g _chrony -m 0750 "$conf"
args=(-nts-retry-dir /etc/chrony/sources.d)
if [ -n "${TLS_CERT:-}" ]; then
    install -o root -g _chrony -m 0440 "$TLS_CERT" "$conf/cert.pem"
    install -o root -g _chrony -m 0440 "$TLS_KEY" "$conf/key.pem"
    cat > "$conf/nts.conf" <<EOF
ntsservercert $conf/cert.pem
ntsserverkey $conf/key.pem
ntsdumpdir /var/lib/chrony
EOF
    args+=(-cert "$conf/cert.pem" -key "$conf/key.pem")
fi
unset TLS_CERT TLS_KEY
set +e

chronyd -d -x -u _chrony -f "${CHRONY_CONF:-/etc/chrony/chrony.conf}" &

setpriv --reuid=_chrony --regid=_chrony --init-groups \
    --inh-caps=+net_bind_service --ambient-caps=+net_bind_service \
    --no-new-privs chrony-status "${args[@]}" "$@" &

trap 'exit 143' TERM INT
wait -n
exit "$?"
