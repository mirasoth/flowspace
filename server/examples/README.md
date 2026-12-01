# API client examples

The `/v1` API is the stable product surface. Every consumer here is just a
client — none of them defines the contract. See
[`openapi/flowspace.yaml`](../openapi/flowspace.yaml) and
[`docs/api-contract.md`](../docs/api-contract.md) for the authoritative rules.

## Generated Go client (SDK)

[`pkg/client/client.gen.go`](../pkg/client/client.gen.go) is generated from the
same spec as the server. [`client/main.go`](client/main.go) is a runnable
end-to-end example: identity → workspace → file upload → session → prompt →
SSE stream.

```bash
# From the server/ directory, with a running flowspace server:
go run ./examples/client -server http://127.0.0.1:8620 -owner acme
```

`-server` is the **root that precedes `/v1`**, not the `/v1` URL itself. With
`FLOWSPACE_BASE_PATH=/v1/flowspace`, pass
`-server http://host/v1/flowspace`. `FLOWSPACE_SERVER` and `FLOWSPACE_OWNER`
are read as defaults.

The generated client models SSE endpoints as ordinary HTTP responses and does
not decode events. Subscribe with a streaming reader (`EventSource` in a
browser, `bufio.Scanner` over `http.Response.Body` in Go) — the example shows
this in `printFirstEvents`.

## curl (no SDK)

```bash
BASE=http://127.0.0.1:8620/v1
OWNER='X-Owner: acme'

curl -H "$OWNER" "$BASE/me"

curl -H "$OWNER" -H 'Content-Type: application/json' \
  -d '{"name":"demo","id":"ws_curl_demo"}' "$BASE/workspaces"

curl -X PUT -H "$OWNER" -H 'Content-Type: text/plain' \
  --data-binary 'hello' "$BASE/workspaces/ws_curl_demo/files/content?path=notes/hello.txt"

curl -H "$OWNER" -H 'Content-Type: application/json' \
  -d '{"name":"curl-demo"}' "$BASE/workspaces/ws_curl_demo/sessions"

curl -N -H "$OWNER" -H 'Accept: text/event-stream' \
  "$BASE/workspaces/ws_curl_demo/sessions/<sessionId>/events"
```

`POST /workspaces` with a caller-chosen `id` is idempotent per owner (201 on
creation, 200 with the same workspace on replay). Error bodies are uniform:
`{"code":404,"message":"not found","error":"not_found","request_id":"…"}` —
branch on `error`, never on `message`.

For browser clients served from another origin, add the page origin to the
server's `FLOWSPACE_CORS_ALLOWED_ORIGINS` allowlist. The
[`web/`](../../web/README.md) reference UI does exactly this.
