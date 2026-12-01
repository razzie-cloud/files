# Files

A private web file manager for S3-compatible storage, including Backblaze B2.
Map a bucket or prefix to a named directory, then browse, upload, download, and
preview, rename, and move files. Moves stay within the selected root directory.
Directories can be read-only or writable, with optional rclone
crypt encryption. Share files and folders through read-only links with optional
passwords and expiration.

Open text, formatted Markdown, PDFs, images, audio, and video directly in the
file preview dialog. Media format support depends on your browser.

File actions use icons with hover and keyboard-focus tooltips. **Move** opens a
folder tree and lets you create a subfolder at the selected destination.

File contents stay in S3. PostgreSQL stores configuration, S3 credentials, and
crypt passwords. Files uses access-gateway for sign-in and user identity; it has
no separate login system or local file sync.

## Try it locally

Use the [Razzie Cloud local quickstart](https://github.com/razzie-cloud/.github#try-it-locally)
with Git, GitHub SSH access, and Docker Compose. It starts Files together with
its database, gateway, and reverse proxy. This repository's `docker-compose.yml`
starts development dependencies only.

1. Create the first administrator at <http://localhost:8080> using the bootstrap
   token from the gateway logs, then sign in.
2. Open <http://files.localhost:8082> and add a **connection** with your
   S3 endpoint, region, credentials, addressing mode, and Read-only or Writable access.
3. Add a directory using that connection, a bucket, and an optional prefix.
   Choose Plain S3 or rclone crypt, then open the directory to manage files.
4. Use **Share** beside an entry or **Sharing** in the toolbar to create a public link.
   Open **Shares** in the sidebar to find and revoke links across all your directories.

For disposable storage, the parent repository also provides an
[S3 demo](https://github.com/razzie-cloud/.github/blob/master/docs/development.md#disposable-s3-demo).
For encrypted directories, keep an independent copy of the crypt passwords and
settings so you can recover the data.

## Deploy it

Run Files behind access-gateway forward authentication with a private backend
port, a PostgreSQL database, and access to your S3 endpoint. The proxy must strip
incoming identity headers and replace them with the gateway's verified headers.

| Setting | Purpose |
| --- | --- |
| `ORIGIN` | Required public Files origin, e.g. `https://files.example.com` |
| `POSTGRES_URI_FROM` | Broker URI endpoint, e.g. `http://database-broker:8080/v1/instances/postgres/files/uri` |
| `NATS_INSTANCE_FROM` | Optional full broker NATS instance endpoint for share cache invalidation, e.g. `http://database-broker:8080/v1/instances/nats/files` |
| `POSTGRES_URI` | Direct database connection; set this or `POSTGRES_URI_FROM`, exactly one |
| `SHARE_ORIGIN` | Optional public sharing origin on a different hostname, e.g. `https://shared-files.example.com` |

Keep every management path behind authentication. The sharing hostname exposes
only `/s/*` and `/static/*` and stays outside gateway forward authentication.
Back up PostgreSQL as well as S3: the database contains credentials and recovery
passwords. Crypt encrypts objects on the server; it is not browser end-to-end encryption.

See the [reference guide](docs/reference.md) for complete proxy examples,
configuration, encryption, sharing, Cast support, upgrades, and development.
Contributor invariants are in [AGENTS.md](AGENTS.md); the
[infra repository](https://github.com/razzie-cloud/infra) provides a Swarm deployment.

The header logo and Razzie Cloud name link to `LANDING_ORIGIN`
(`--landing-origin`, default `https://razzie.cloud`). Set this to the exact
HTTP(S) origin of your landing page, without a trailing slash. The adjacent
service name opens this app. Compose and Swarm set the landing origin for their
local/public domain. Public Files shares retain their read-only navigation.

Set `ACCESS_GATEWAY_URL` (`--access-gateway-url`) to the gateway's exact origin,
for example `http://access-gateway:8080` on the private container network, to
require signed proxy identity. Startup fetches `/.well-known/paseto-keys` and
fails if discovery fails. Expired key sets refresh on use; stale keys are never
accepted. Caddy must strip incoming `X-Auth-Request-Token` and copy the gateway's
value alongside UUID/name. The service verifies the PASETO signature, issuer,
public app `ORIGIN`, expiry, method, URI and matching identity headers.
An empty setting retains trusted-proxy header mode. See the gateway's
[signed identity contract](https://github.com/razzie-cloud/access-gateway/blob/master/docs/reference.md#signed-proxy-identity).

## Broker discovery authentication

Set `BROKER_TOKEN_FILE` / `--broker-token-file` to a mounted per-client token
and add the public `?client=<client_id>` to each `*_URI_FROM` URL. The gateway
uses one token for its PostgreSQL and Valkey grants. Inline token parameters,
duplicate authentication parameters and invalid/unreadable token files fail
startup. Omitting the token-file option preserves tokenless discovery.
`BROKER_CA_FILE` / `--broker-ca-file` adds the operator CA for verified HTTPS;
normal system CA trust remains enabled. Discovery refuses redirects, limits
responses to 4096 bytes, uses five bounded attempts with five-second deadlines,
and emits diagnostics without URLs, tokens, response bodies or raw HTTP errors.
Authentication failures never retry without the configured credential.

## Shared S3 connections

Personal connections remain owner-managed. With `ACCESS_GATEWAY_URL` configured,
users whose verified gateway assertion has `admin=true` see a **Shared** switch
when adding a connection. It defaults off. Shared connections are available to
all users of this service, but only current administrators can add, edit or remove
them. This also applies to the original creator after demotion. Shared status
cannot change after creation; the database enforces this invariant. Legacy proxy
mode without signed gateway verification never grants shared-management rights.

A shared connection also has **Add user ID as a prefix**, initially off. With it
on, a mapping resolves to `s3://<bucket>/<gateway-uuid>/<mapping-prefix>/`; an empty
mapping prefix resolves to the user's UUID root. The UUID root sits outside
rclone encryption, preserving compatible crypt layouts within each user's root.
This switch cannot change while any user has an attached mapping. Detach mappings
to change it; no S3 objects are moved or deleted. Prefix-off connections allow
users mapping the same bucket/prefix to access the same objects.

Mappings, encryption passwords and recovery records remain personal. Users never
receive the shared S3 credentials. Files and Notes own independent connection
records: sharing within one service does not copy settings into the other.
The directory form previews the effective path when choosing a connection.

### Fixed buckets and connection actions

Every connection card has **Use connection**, which opens directory/notebook
setup with that connection selected. Connection setup includes **Fixed bucket
(optional)**. Leave it blank to choose a bucket for each mapping. When set, the
mapping form fills that bucket and makes it read-only; changing the connection
updates this field and restores a draft bucket when returning to an unrestricted
connection. Handlers, storage constructors and locking SQL triggers reject bucket
overrides, including bucket-access tests. Omitted bucket values resolve to the
fixed bucket on the server.

A connection can be restricted to a bucket only if every existing mapping, across
all users, already uses it. Incompatible restrictions return a conflict. Clearing
the restriction preserves each mapping's saved bucket and never moves S3 data.

New connections default **Use path-style bucket addressing** off. Existing saved
choices are preserved. Enable it for providers that need it, including the local
`http://s3-demo:9000` fixture.
