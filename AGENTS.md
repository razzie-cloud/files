# Files development

This is the independent `github.com/razzie-cloud/files` Go 1.27 repository and a
submodule of Razzie Cloud. Keep service changes here and deployment changes in infra.

Use rclone's Go S3 and crypt APIs. Never shell out to rclone, implement custom
encryption, or expose rclone RC. Preserve the guarded egress proxy: validating
an endpoint form alone cannot prevent DNS rebinding or redirect-based SSRF.
Initialize rclone helpers before requests and isolate every crypt cache alias.

Frontend: embedded HTMX and PicoCSS only; retain vendored licenses. No SPA or
frontend build pipeline. Keep CSP-compatible settings and escaped templates.
The main HTMX fragment includes sidebar navigation and the current view; the
public share shell never includes management links. Layout/theme rules live in
`internal/web/static/app.css` and follow the browser's light/dark preference.
Use PicoCSS switches (`type="checkbox" role="switch"`) for every binary toggle,
including confirmations and Cast options. Exclude switches from text-input sizing
rules so Pico retains their dimensions and focus/checked styling.

The shared account header uses `static/account-header.css`, identical to Gateway
and Notes: shield, gateway-linked username and inline Administrator badge only
for the verified signed admin role. Public shares omit identity. Use the public
issuer through `gatewayidentity.AccountURL`, never the private discovery URL;
keep its helper/tests synchronized with Notes. Settings stay in sidebar navigation.
See parent docs/brand/README.md's signed-in account-header contract for future UI.

File previews reuse the authorized download route for personal files and public
shares. Keep UTF-8 text/Markdown reads bounded to 2 MiB and escape plain text.
Goldmark must retain safe rendering defaults; raw HTML, document images, and
relative links must not run code, fetch resources, or expand a share's scope.
Document frames use script-free CSP sandboxing. Native PDF viewing allows only
same-origin framing and retains byte ranges; browser format support varies.
Audio/video playback must stop and release its source when closing, navigating
between previews, or replacing the listing through HTMX.

User identity comes only from proxy-supplied X-Auth-Request-User UUIDs.
Directory/share metadata lookups are owner-scoped.
Connections admit owned personal or shared records; only a signed gateway admin
may create/edit/remove shared connections, including the original creator. Shared
status is immutable. User-ID prefixing is shared-only and locks while any user
has an attached directory. Resolve credentials using the connection creator, crypt
secrets using the directory owner, and physical prefixes using the directory
owner UUID. Preserve database scope/prefix triggers and mapping revision checks.
Management traffic must pass through the gateway.
Public shares use a separate SHARE_ORIGIN hostname and capability-only router;
never accept proxy identity there. Only the random share-token lookup is unscoped;
use its persisted owner to resolve the directory and its available connection.
Read S3 credentials under the connection creator and crypt secrets under the
share/directory owner. Shares are
immutable and bound to directory IDs with deletion cascading; never resolve a
share by directory name or physical S3 location. Public operations are read-only.
Optional share expiration is checked on every public request, including cache hits
and password unlock; session cookies must not grant access past that deadline.
Keep the fixed 30-second bounded snapshot cache, fail closed after expiry, and
invalidate locally on management changes. Optional JetStream notifications clear
other replicas' caches without blocking writes or affecting readiness. Password sessions are share-scoped,
signed, host-only cookies; never render passwords, hashes, or signing keys.
Enforce read-only access before opening storage, and recheck after write locks.
Store secrets as owner-scoped PostgreSQL records; keep them out of rendered forms
and logs. Retain crypt recovery secrets when deleting mappings. Config deletion
must never remove S3 objects. Runtime needs no secret directory or encryption key.
Keep the read-only legacy importer transactional and never overwrite/delete old files.

Run `gofmt`, `go build ./...`, `go vet ./...`, `go test ./...`, and
`go test -race ./...`. Tests start in-memory S3 HTTP servers. PostgreSQL tests
use `TEST_DATABASE_URL` only on loopback and create/drop random schemas. Without
that variable they skip. The two-peer cache test uses a disposable loopback
`TEST_NATS_DISCOVERY_URL` with `TEST_NATS_BROKER_TOKEN_FILE` for token mode.
Never point tests at production or use a production
Docker daemon. Add migrations rather than changing deployed schema migrations.

Do not push images, publish the repository, or deploy without authorization.

When ACCESS_GATEWAY_URL / --access-gateway-url is configured, initialize
internal/gatewayidentity before serving. Require X-Auth-Request-Token on every
management route and verify its v4.public signature. The dedicated GET/HEAD
`/static/*` handler serves public embedded files before identity verification.
Verify issuer/audience/time, exact method/URI and UUID/name header equality. Cache public
keys only until expiry; discovery outages must not extend trust. Keep the verifier
and tests synchronized with the other S3 app's independent copy. Empty gateway URL
preserves trusted-proxy mode; public Files capabilities and health probes bypass
identity. All app-owned admin actions use `IsAdmin`/`store.IsAdmin` with signed
admin=true, including Notes maintenance APIs. Legacy proxy mode never grants
admin rights. Use ordinary /forward_auth for these apps; proxy markers and
unsigned role headers must not grant administrative authority.

Broker discovery uses BROKER_TOKEN_FILE / --broker-token-file and optional
BROKER_CA_FILE / --broker-ca-file. Discovery URLs carry only public client IDs.
Keep the common broker discovery code and tests synchronized across first-party
apps. Files owns its NATS instance response parser.
Never log discovery URLs or raw HTTP errors; no authentication fallback is allowed.

Personal connections support an optional fixed bucket. Shared connections require
an explicit bucket, even without quotas. Legacy shared records without a bucket
remain saved but cannot open storage until an administrator fixes them.
Use `Connection.BucketFor` before mapping validation/storage access and under the
connection row lock when saving mappings. Never trust the read-only form field.
SQL triggers reject mapping overrides and connection restrictions incompatible
with any user's existing mappings. Clearing a restriction retains saved mapping
buckets. New connection forms and SQL defaults use path_style=false; retain
existing saved choices and explicitly enable it for the local S3 demo.

Connection listing probes must accept a successful empty S3 listing without
requiring a directory-marker HEAD. Keep normal directory-marker behavior for
filesystem operations. Probe the same fixed bucket/user-prefixed location through
the guarded rclone client, never the bucket root as a fallback. Missing buckets
and denied listing access remain errors; probing must never create objects.

File rename/move stays inside one owner-scoped directory mapping. Use the mapped
rclone S3/crypt handle, reject existing file/folder destinations, lock both
physical keys with Repository.LockMany on one session, and recheck access and
mapping/connection revisions after acquiring locks. Copy must finish before
source removal; a removal failure preserves the destination and reports that
both copies may exist. Keep lazy folder listing and subfolder creation within
the same root, with bounded listings and read-only enforcement. HTMX errors must
retain dialog drafts/tree selection; keep normal form fallbacks and public shares
read-only. File shares remain path-bound and do not follow moved/renamed files.

Use **connection** for saved S3 provider settings in UI labels, help, errors and
documentation. Reserve **storage** for the data, provider or physical location;
do not use it as another name for a connection. Preserve existing routes, form
fields and database identifiers when changing wording.

## Localization

Every UI change must include English source messages and Hungarian catalog entries,
including accessible labels, configured cards, browser copy and errors. Keep machine
identifiers and user content literal. Catalog files are BCP 47 tags; adding a catalog
registers its language automatically. Keep all catalogs' source keys and placeholders
in sync. Run the module tests (including translation coverage) and the parent's
`make test-localization`; inspect both languages/themes at mobile/tablet/desktop.

## Storage quotas

Only shared connections have optional total byte limits; user ID prefixing also
allows an independent per-user limit. Total scope is the entire fixed bucket,
user scope the complete physical UUID prefix. Count raw current object bytes,
including crypt overhead, once per physical scope. Detached mappings retain usage.
All recognized aliases in Files must enforce the same physical policies.

Keep quota enforcement in the metered storage mutation path, including streaming
uploads, replacements and moves. Atomically reserve against every applicable
limit in PostgreSQL before passing growing bytes to S3. Moves reserve possible
copy/delete duplicates. Never expire reservations by wall clock. Recovery needs
a full stable scan with the exclusive bucket publication lock; scope discovery
must work without attached directories. Preserve physical object locks, generation
checks, signed administrator management and exact integer-byte parsing. Unknown
usage blocks growth, while reads, deletions and shrinking replacements stay usable.
Upgrade all replicas before enabling quotas; external writers and database-session
loss during S3 operations remain outside a strict cross-system guarantee.
