#!/bin/sh
# Generates random secrets for the local demo the first time it is started.
set -eu
cd "$(dirname "$0")"
[ -f .env ] && exit 0
umask 077
cat > .env <<EOF
POSTGRES_PASSWORD=$(openssl rand -hex 16)
PROXY_SECRET=$(openssl rand -hex 32)
DSN_ENCRYPTION_KEY=$(openssl rand -hex 32)
EOF
