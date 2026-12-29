#!/bin/bash
# Creates the secrets the manifests refer to. Nothing secret is kept in git.
#
#   DEX_ADMIN_PASSWORD_HASH='$2y$...' ./create-secrets.sh
#
# Make the hash with: htpasswd -nBC 12 "" | tr -d ':\n'
# Refuses to run twice: a new encryption key makes saved connections unreadable.
set -euo pipefail
cd "$(dirname "$0")"
: "${DEX_ADMIN_PASSWORD_HASH:?set DEX_ADMIN_PASSWORD_HASH}"

proxy_secret=$(openssl rand -hex 32)
db_password=$(openssl rand -hex 16)

kubectl apply -f k8s/00-namespace.yaml
kubectl create -f - <<EOF
apiVersion: v1
kind: Secret
metadata: {name: queryexplorer-secrets, namespace: quintus}
stringData:
  QE_DB_DSN: 'postgres://queryexplorer:$db_password@postgres.quintus.svc.cluster.local:5432/queryexplorer?sslmode=disable'
  QE_DSN_ENCRYPTION_KEY: '$(openssl rand -hex 32)'
  QE_PROXY_SHARED_SECRET: '$proxy_secret'
---
apiVersion: v1
kind: Secret
metadata: {name: oauth2-proxy-secret, namespace: quintus}
stringData:
  client-secret: '$(openssl rand -hex 32)'
  cookie-secret: '$(openssl rand -hex 16)'
---
apiVersion: v1
kind: Secret
metadata: {name: postgres-secret, namespace: quintus}
stringData:
  password: '$db_password'
---
apiVersion: v1
kind: Secret
metadata: {name: dex-secret, namespace: quintus}
stringData:
  admin-password-hash: '$DEX_ADMIN_PASSWORD_HASH'
---
apiVersion: traefik.io/v1alpha1
kind: Middleware
metadata: {name: inject-proxy-secret, namespace: quintus}
spec:
  headers:
    customRequestHeaders:
      X-Auth-Proxy-Secret: '$proxy_secret'
      X-Auth-Request-Groups: qe-admins
EOF
