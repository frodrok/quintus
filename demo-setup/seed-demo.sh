#!/bin/sh
# Adds a connection and two masked example queries through the API.
set -eu
cd "$(dirname "$0")"
. ./.env
API=http://localhost:8888/api

api() { curl -fsS -b demo_user=user-admin-001 -H 'Content-Type: application/json' "$@"; }

i=0
until existing=$(api "$API/connections/" 2>/dev/null); do
  i=$((i + 1))
  [ "$i" -lt 60 ] || { echo "Quintus did not start" >&2; exit 1; }
  sleep 1
done
case "$existing" in *'"name":"Demo shop"'*) exit 0 ;; esac

connection=$(api "$API/connections/" -d @- <<EOF | sed 's/.*"id":"\([^"]*\)".*/\1/'
{"name":"Demo shop","driver":"postgres","read_only":true,
 "dsn":"postgres://queryexplorer:$POSTGRES_PASSWORD@postgres:5432/awesome_webapp?sslmode=disable"}
EOF
)

api "$API/queries" -o /dev/null -d @- <<EOF
{"name":"Customers by city","connection_id":"$connection",
 "sql":"SELECT first_name, city, email, personnummer AS id_number FROM customers WHERE city = :city",
 "parameters":[{"name":"city","type":"string","required":true,"default":"Stockholm"}],
 "column_masks":[
  {"column":"personnummer","visible_to_groups":["pii-approved"],"mask":"redacted"},
  {"column":"email","visible_to_groups":["pii-approved"],"mask":"partial"}]}
EOF

api "$API/queries" -o /dev/null -d @- <<EOF
{"name":"Customers, some rows hidden","connection_id":"$connection",
 "sql":"SELECT first_name, last_name, city, is_female(personnummer) AS hide FROM customers ORDER BY id",
 "row_mask":{"condition_column":"hide","visible_to_groups":["pii-approved"]}}
EOF
