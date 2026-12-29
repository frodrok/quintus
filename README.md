# Quintus

Let people run approved SQL without showing everyone the sensitive columns.

Teams often need answers from a production database, but giving everyone database access also gives them personal data. Quintus sits in between: an editor saves a query and marks what is sensitive, others fill in the parameters and run it, and every run is logged.

![The audit page lists who ran which query and whether protected columns were shown or masked](docs/audit.png)

The same saved query, run by two people:

| User | first_name | city | email | id_number |
|---|---|---|---|---|
| Approved for personal data | Erik | Stockholm | erik.johansson@example.com | 19850312-0131 |
| Viewer | Erik | Stockholm | e\*\*\*@example.com | \*\*\*REDACTED\*\*\* |

![A viewer sees the masked result](docs/masked.png)

`id_number` is really `personnummer AS id_number`. The mask follows the column, not the name.

## Try it

You need Docker, `make`, `curl` and `openssl`.

```bash
make demo-up     # http://localhost:8888
make demo-down
```

The demo has made-up customers and two saved queries. Switch between an admin, an editor and a viewer in the bar at the bottom. Random secrets are written to `demo-setup/.env` on the first start.

## What it does

- **Saved queries** with typed parameters, sent to Postgres as bind variables.
- **Column masks:** `redacted`, `partial`, `hash` or `null`, with a list of groups that may see the real value.
- **Row masks:** hide a whole row when a condition column is true.
- **Roles** from your identity provider's groups: viewer, editor, admin. Ad-hoc SQL is a separate group.
- **Limits per connection:** queries run in a read-only transaction with a time limit.
- **Audit page:** who ran what and when, and which protected columns they could see in clear. Other users see their own runs.
- **Ask in plain language** (optional): a local model writes the SQL through [Ollama](https://ollama.com).

## How masking works

Masking fails closed. If Quintus cannot tell whether a value is protected, the query is stopped before it runs.

1. Quintus asks Postgres to describe the query. For every output column, Postgres reports which table column it is read from, through aliases, subqueries and CTEs.
2. A column is masked if its source or its output name matches a rule. If several rules apply, the strictest wins.
3. A computed column, such as `upper(personnummer)` or `count(*)`, has no single source. It stops the query unless the editor has added a mask for it, or declared it safe with the type `none`. Columns read from a view are treated the same way.
4. A row mask stops the query if its condition column is missing or appears twice. A `NULL` condition hides the row.
5. Invalid rules are rejected when the query is saved, and stop the query if they are already stored.
6. While masking is active, database errors are reduced to their error code, because Postgres can quote the value it failed on.

These checks only apply to people who are not allowed to see the protected values.

## What the audit page can answer

"Who may have seen personal identity numbers in March?" Filter on dates and "May have shown protected data".

Each run records the SQL, the parameters, the number of rows, which columns were masked and which protected columns the user was allowed to see. Ad-hoc runs, and runs from before this was recorded, are shown as unknown rather than safe.

## Asking in plain language

The AI page turns a question into SQL with a model you run yourself. The model gets the question and the names and types of the tables' columns, never any rows.

```bash
ollama pull lfm2
make demo-up

# or use another model
OLLAMA_MODEL=qwen2.5-coder:7b make demo-up
```

The browser calls Ollama directly, by default on `localhost:11434`. The address and model are built into the frontend, so changing them needs a rebuild, which `make demo-up` does.

The model suggests, a person decides: the SQL is shown first and **nothing runs until you press Run**. You can edit it before that. It then runs as an ad-hoc query, so it needs the ad-hoc group, it is logged, and it follows the connection's read-only and time limits, but it is not masked.

## Architecture

```
browser -> auth proxy -> Quintus (Go, serves the Vue app) -> target databases
                              |
                              +-> Postgres: queries, encrypted connections, run log
```

Quintus has no login of its own. An auth proxy signs the user in, sets identity headers and adds a shared secret that Quintus checks. Connection strings are encrypted with AES-256-GCM.

| Path | Contents |
|---|---|
| `src/backend/internal/mask` | Masking rules |
| `src/backend/internal/executor` | Runs queries and resolves column sources |
| `src/frontend` | Vue app |
| `demo-setup` | Docker Compose demo with a fake auth proxy |
| `deployment` | Kubernetes manifests with Traefik, oauth2-proxy and Dex |

## Known limitations

- **Editors are trusted.** They write the masks, so they can also leave them out.
- **Ad-hoc SQL is not masked.** Only give that group to people who may see everything.
- **Filters can reveal values.** A query with `WHERE personnummer = :x` confirms a match even when the column is masked.
- **Rules match on column name, not table.** A protected value stored under another name needs its own rule.
- **`hash` is not anonymous.** Values with few combinations, such as personal identity numbers, can be guessed and compared.
- **`read_only` is a second line of defence.** It uses a read-only transaction, which does not limit what a powerful database user can do outside the database's own tables. Connect with a user that only has read rights.
- **The audit log contains what people searched for.** Parameters are stored as typed, so a search for an identity number is saved too. There is no automatic deletion yet.
- **The audit log is an ordinary table.** Anyone who can write to the Quintus database can change it.
- **The Kubernetes manifests are a development setup** exported from a test cluster. They give every signed-in user the admin group.
- Only Postgres is supported.

## Development

```bash
cd src/backend
go test ./...

# Also run the masking tests against a real, disposable Postgres
docker run -d --rm --name quintus-test -e POSTGRES_PASSWORD=test -p 127.0.0.1:55432:5432 postgres:16-alpine
QUINTUS_TEST_DSN='postgres://postgres:test@127.0.0.1:55432/postgres?sslmode=disable' go test ./...
docker stop quintus-test
```

For Kubernetes, create the secrets with `deployment/create-secrets.sh` before applying the manifests.

## License

[Apache License 2.0](LICENSE)
