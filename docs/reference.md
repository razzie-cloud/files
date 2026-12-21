# Files reference

See the [README](../README.md) for the first run and [AGENTS.md](../AGENTS.md)
for development invariants.

- [Authentication and proxy setup](#authentication)
- [Sharing](#sharing) and [Google Cast](#google-cast)
- [Configuration](#configuration) and [storage setup](#using-storage)
- [Directory sizes](#directory-sizes) and [storage quotas](#optional-storage-quotas)
- [Secrets, recovery, and legacy upgrades](#secret-storage-and-recovery)
- [Development](#development-and-checks) and [image publishing](#publish-an-image)
- [Health probes](#health-probes) and [logging](#logging)

## Implementation and media previews

The Go service embeds **rclone v1.75.2** as a library. It composes the S3 backend
with optional rclone `crypt`, with no subprocess, RC API, or custom encryption.
The executable embeds HTMX 2.0.8, PicoCSS 2.1.1, templates, and local assets.

The desktop interface has sidebar navigation, directory cards, Pico breadcrumbs,
and a file table beside directory information and upload/new-folder forms.
Connection, directory, and share settings keep their existing form fields and
actions. Small screens stack panels and file rows, with wrapping icon actions.
Colors follow the browser's light/dark preference; no theme preference is stored.
HTMX refreshes navigation together with the main view. Public shares use a simpler
read-only shell without management navigation or owner identity metadata.
The recipient page shows one read-only indicator. Single-file shares use a card
with the filename, format and size, plus Preview (when supported), Download and
eligible Cast actions. Folder shares keep a compact table on small screens,
neutral filename links and folder/file counts; paginated counts explicitly refer
to the current page. The header and footer do not repeat access restrictions.
Folder and parent links, breadcrumbs, pagination, directory cards and settings
links update the main panel through HTMX while retaining the header. Public-share
folder navigation follows the same pattern within the capability URL. The address
bar follows navigation, and direct URLs remain complete pages. History snapshots
stay disabled; Back/Forward loads a fresh page. Downloads, previews, dialogs and
cross-app links retain their separate behavior. Keyboard focus moves to the new
view heading after panel navigation.
The header aligns with its content frame, including on public share pages.
Anchor navigation briefly outlines the destination panel. File browsing has
Upload and New folder shortcuts to the corresponding panels. Repeated navigation
and anchored HTMX replacements refresh the cue; ordinary page loads and unanchored
updates do not highlight a default panel. Reduced-motion users get a temporary
static outline instead of a fade. The workspace fills the frame with equal
left/right padding, without an additional inner width cap.
Binary settings and confirmations use PicoCSS switches throughout, including
Cast shuffle/loop controls. Their labels provide larger click/tap areas, and
switch sizing is kept separate from text inputs so focus and panel highlights
do not collapse the controls. Form field names, values, and required confirmation
behavior are unchanged.

Text, Markdown, PDF, image, audio, and video files have an **Open** action in private
folders and public shares. Previews use a native HTML dialog, keeping the folder
in place. Previous/Next moves through previewable files on the current listing
page; Escape, the close button, or the backdrop closes the dialog. Download and
Open in new tab remain available, including when the browser cannot display a file.

Text previews support UTF-8 (with an optional BOM) up to 2 MiB. Plain text,
logs, CSV/TSV, JSON, YAML, TOML, configuration files, common source files, and
README/LICENSE-style files display as escaped text. HTML, XML, and scripts also
display as text. Binary data, unsupported encodings, and larger text files show
a download suggestion. Markdown (`.md`, `.markdown`, `.mdown`, `.mkd`) renders
headings, lists, emphasis, fenced code, tables, task lists, and strikethrough.
Raw HTML is omitted. Embedded images and relative links display their text only;
they cannot request other files or expand a public capability. External links
open separately without a referrer or opener. Document frames deny scripts,
forms, embedded resources, and parent navigation using CSP and sandboxing.

Audio previews use native playback, volume, and seeking controls for MP3,
M4A/M4B, AAC, Ogg/Opus, WAV, FLAC, WebM audio (`.weba`), and AIFF. Playback
starts when you press Play and stops when closing the dialog, moving to another
file, or replacing the listing through HTMX. Unsupported or malformed audio
shows a download suggestion; actual codec support depends on the browser.

PDFs use the browser's native viewer. PDF navigation and audio/video seeking retain
streamed byte ranges, including for rclone-encrypted files. Images include JPEG,
PNG/APNG, GIF, WebP, AVIF, SVG, BMP, ICO, TIFF, HEIC, and HEIF; actual format and
codec support depends on the browser. SVG previews deny scripts and subresources.
PDF responses allow framing only by the same origin; the application continues
to deny framing of its management and public browsing pages. No conversion
service or external document viewer receives file contents.

Audio browser regression checks: `go run tests/audio-browser.go` with Go and
Chromium installed. `CHROMIUM_EXECUTABLE_PATH` optionally selects
an existing Chromium executable. The checks use disposable HTTP fixtures and
cover playback, seeking, errors, cleanup, and HTMX on desktop/mobile layouts.

## Directory sizes

Only the directory cards on the main page show a total. It counts current S3
object bytes under the mapped prefix, including rclone encryption overhead;
it excludes historical object versions and unfinished multipart uploads. Empty
directories show `0 B`; unmeasured or uncertain totals show **Size pending**.
Subdirectory listings and public shares retain their existing file sizes.

Files runs River v0.27.0 in its existing PostgreSQL database, with two scan
workers per replica. The elected queue leader checks for due locations every
minute and on startup. A successful full scan makes a location due again after
24 hours; outages, retries and queue load can delay completion. The last success
time persists across restarts, and normal writes never postpone reconciliation.
Startup applies the additive Files migration and serialized River migrations;
there are no extra credentials, services or environment settings to prepare.

Measurements are shared by S3 endpoint, bucket and exact effective physical
prefix, independently of saved connection IDs, owners and crypt settings.
User-ID prefixing remains part of that physical prefix. Different custom
endpoints and AWS partitions have separate namespaces. Endpoint aliases for the
same provider are conservatively treated as different locations. Matching
directories share a scan lock and fresh result across replicas, avoiding repeated
S3 listings. A recursive, paginated listing sums raw object sizes without
downloading objects, running per-object HEADs or applying the browser entry limit.
Failed or incomplete scans never replace the last successful total.

Uploads (including replacement), deletion and moves compare raw object sizes
before and after the operation and atomically adjust every measured mapping
containing the affected keys. These checks add bounded HEAD requests to writes.
Physical object locks coordinate accounting even through independent saved
connections. Moves that copy successfully but fail to remove the source count
both copies. Unknown S3 outcomes invalidate totals for prompt reconciliation;
an accounting failure never changes an acknowledged S3 operation into a failure.

Listings run without blocking writes. Before publishing, a scan tries to lock
its bucket and compares a generation counter; active or overlapping Files mutations cause
a retry instead of overwriting newer accounting. S3 and PostgreSQL have no shared
transaction: crashes between the two systems, old replicas during an upgrade,
direct bucket access and application bugs can cause temporary drift. Daily full
reconciliation repairs it. Upgrade every replica for immediate write accounting.
Continuous writes within a bucket can delay a stable full scan. Job payloads
contain mapping/owner IDs only; workers resolve current scoped connections and
credentials, retaining guarded S3 egress and ordinary read-only policies.

`directory_sizes`, `size_buckets` and River tables contain derived data; connection,
directory, secret and share tables remain durable settings that require backups.
Removing a directory mapping still leaves its S3 objects intact. Old unused
physical measurements are harmless and are not exposed without a current
owner-scoped mapping.

## Authentication

All management routes on `ORIGIN` must run behind access-gateway forward authentication. Files
trusts `X-Auth-Request-User` (canonical UUID) for ownership and
`X-Auth-Request-Name` for display. It has no account database or login endpoint.
The proxy must remove incoming identity headers and replace them with verified
gateway headers. Do not publish the backend port or permit untrusted peers on
its private network. Internal `/healthz` and `/readyz` do not require identity;
the management proxy must protect these paths too. The separate sharing proxy
only exposes `/s/*` and `/static/*`, returning 404 for everything else.

Example Caddy route (the gateway must allow this exact files origin):

```caddyfile
files.example.com {
    route {
        request_header -X-Auth-Request-User
        request_header -X-Auth-Request-Name
        request_header -X-Auth-Request-Token
        forward_auth access-gateway:8080 {
            uri /forward_auth
            copy_headers X-Auth-Request-User X-Auth-Request-Name X-Auth-Request-Token
        }
        reverse_proxy files:8080
    }
}
```

Protect every path, including `/_auth/callback`. The gateway handles its callback
through forward auth. Gateway sign-out revokes subsequent requests; existing
streams run until completion/cancellation. All application mutations require a
matching Origin header. There is no special admin bypass.

## Sharing

Set `SHARE_ORIGIN=https://shared-files.example.com` and point that hostname at
Caddy. Preserve the original Host header when proxying. Keep management on
`ORIGIN` behind forward auth; the share host deliberately allows unauthenticated
visitors and must not be added to the gateway's `FORWARD_AUTH_ORIGINS`.

```caddyfile
shared-files.example.com {
    route {
        request_header -X-Auth-Request-User
        request_header -X-Auth-Request-Name
        request_header -X-Auth-Request-Token
        @shared path /s/* /static/*
        reverse_proxy @shared files:8080
        respond 404
    }
}
```

Use **Share** beside a file/folder, or **Sharing** in the directory toolbar.
Leave the path empty and select Directory to share the entire mapped directory.
Open **Shares** in the sidebar (`/shares`) to find links across all your directories,
including expired links. Cards show the directory, path, password requirement and
expiration. Copy the link, open an active share, or revoke it without leaving the
overview. The directory sharing page also keeps its own list and links to the
overview. Both lists work on read-only connections and use saved metadata without
opening S3. Public pages allow read-only browsing, downloading, previewing, and casting, with
pagination and HTTP range downloads; rclone crypt decryption works normally.
Directory shares include descendants and future contents. Links are live views:
replacing an object at the same path changes what recipients download.

Password-free share pages include Open Graph metadata with the file or folder
name for link previews in Discord and other apps. JPEG, PNG, GIF, WebP and AVIF
file shares also advertise the existing inline image URL for a thumbnail.
Recognized video and audio file shares publish `og:video` or `og:audio` with
the inline media URL and matching MIME type; video shares use `video.other`.
Playback support depends on the receiving app and codecs. Video poster images
are not generated, so apps that require one may show only the title.
Folder previews use the shared folder's name (or the current subfolder's name
for a direct subfolder link), without advertising images from its contents.
Password-protected shares omit this metadata even after unlocking. Preview
media use the normal share access, expiration and revocation checks; external
apps may retain previews they have already fetched.

Set **Expires after** to a positive whole number of minutes, or leave it blank
for no expiration. The management page shows the deadline in UTC. Expired links
return 404 for browsing, downloads, and password entry, even with cached metadata
or an existing password cookie. Password sessions end at the earlier of 12 hours
or the share deadline. Expired records remain visible to their owner for removal;
no cleanup job is required. Downloads already in flight may finish.

Each random 256-bit link is permanently bound to the owner's **directory ID** and
relative path/type. Renaming a directory keeps its shares; deleting its
configuration cascades to its shares. Recreating the same name, bucket, or prefix
does not restore them. Scope/password/expiration changes require revoking and creating a new
link. Share URLs are bearer credentials; keep them private when appropriate.

Optional passwords are stored as bcrypt hashes (maximum 72 UTF-8 bytes). A correct
password sets a host-only, HttpOnly, SameSite=Lax session cookie scoped to that
share's path, with Secure on HTTPS. Browser sessions have a maximum lifetime of
12 hours and survive service restarts/replica changes using a persisted per-share
signing key. Password checks have two concurrent slots and a process-wide limit
of two attempts per second with a burst of five. Public mutations require the
exact sharing Origin. User-supplied identity headers cannot unlock shares or
expose management routes on the sharing host.

Each replica caches share, directory, connection, and storage credentials for a
fixed **30 seconds**, with at most 1,024 entries and coalesced concurrent loads.
Refreshes reuse this snapshot without database queries; S3 listings/content stay
live. Missing links are cached for five seconds. Backend errors are not cached,
and expired snapshots are never served on errors. Management changes clear the
local cache. When `NATS_INSTANCE_FROM` is set, Files updates a key in its
JetStream account and each replica watches it to clear its own cache. The key
carries no share IDs, credentials, or storage settings. Delivery is asynchronous
and outages fall back to the same 30-second cache expiry. Downloads already in
flight may finish. Responses use `no-store` to
prevent browser caching of HTML and passwords.
`Referrer-Policy: same-origin` preserves browser-generated Origins for native
forms and suppresses referrers to other origins. Same-origin requests may include
the capability URL as Referer; keep raw capability URLs out of logs.

## Google Cast

Choose **Cast** beside an MP4, or **Cast slideshow** above a folder listing,
including the directory root. The sender uses Google's Default Media Receiver
without registration or a custom receiver. Videos stream unchanged. H.264 MP4 is the
compatibility baseline; HEVC depends on the receiver and the file's codecs.
JPEG/PNG slideshows include direct children across all listing pages, sorted by
filename, within `MAX_LIST_ENTRIES`. Files prepares an in-memory copy for Cast,
applies JPEG EXIF orientation and fits the picture within 1280×720 without
upscaling or cropping. The copy keeps its JPEG or PNG format and omits source
metadata. PNG transparency is preserved. Original objects, downloads and
previews are unchanged. Repeated loads and idle behavior still need real-device
validation.

To bound memory, each replica prepares one picture at a time. Inputs are
limited to 64 MiB, 32,768 pixels per side and 52 megapixels for JPEG or
24 megapixels for PNG. Both the sender's HEAD check and the receiver's GET
prepare the picture independently. Byte ranges apply to the prepared copy.
If Files rejects a picture as too large (413) or unreadable (415), try a
smaller or freshly exported copy. A receiver load error after a successful
check can also indicate that the device cannot reach the share host.

Use HTTPS in supported desktop/Android Chrome, with the browser and receiver on
the same reachable network. The receiver must reach the public `SHARE_ORIGIN`
host and Google services; loopback-only development URLs cannot serve a TV.
The SDK is loaded only when a casting action is shown. Local app code remains
embedded; CSP permits specific gstatic sender script paths. Media CORS permits
`https://www.gstatic.com` and configured management/share origins without
credentials. Actual SDK dependencies and receiver CORS requests remain hardware
acceptance items; do not broaden management CORS to fix receiver requests.

Device selection precedes the first share creation, so canceling creates no share.
While connected, another Cast action reuses that receiver without reopening the
session-management picker.
Authenticated casting creates one ordinary passwordless share, visible in
**Sharing**, with a server-selected `CAST_SHARE_TTL` deadline (default `6h`,
positive and at most `24h`; same configuration on every replica). Folder shares
include descendants, non-image files, and future contents even though slideshow
entries include only the current folder's pictures. Stop, replacement, or failed
startup attempts share revocation. A lost response or closed tab relies on expiry;
expired records remain visible for manual removal. Metadata creation works on
read-only directories and connections.

Existing public shares have the same actions. Unlock password-protected shares
first: the sender delegates a signed ticket for the exact video or slideshow
folder. The ticket expires by the earliest of `CAST_SHARE_TTL`, the password
session deadline, or the original share's expiry. Public casting creates no
persisted share, and Stop never revokes the owner's original share. A delegated
ticket remains valid until its deadline or parent revocation. Existing cache
rules bound cross-replica revocation to 30 seconds; delivered bytes and pictures
cannot be recalled.

The document-local controller survives HTMX navigation. Video supports normal
remote play/pause, seeking, volume, and Stop. Stop ends the owned browser/receiver
session, including an idle session; new Cast actions become available once the
SDK finishes disconnecting. Slideshows support previous/next,
retry, pause/resume, 2–300 seconds per picture (default 10), shuffle, and loop.
Only one LOAD is active; rapid selections coalesce. A failed picture pauses for
retry/skip; authorization failure stops playback. Hiding the page pauses timed
advancement; return and explicitly Resume. Reloading loses slideshow state,
and reconnection does not silently restart timers or create shares.

Protocol: form POST `/directories/{id}/cast` creates an owner playback description;
form POST `/s/{share}/cast` describes public playback. Capability GET/HEAD
`/s/{share}/media?path=...` delivers validated MP4/JPEG/PNG with ranges; GET
`/s/{share}/slideshow?path=...` returns the bounded picture manifest. Password
capabilities add a `ticket` query parameter. URLs/tickets are credentials: keep
in memory and out of logs or persistent browser storage. MP4 header validation reads
at most 64 KiB and does not establish full-file integrity or codec support.
Photos are decoded in full before delivery.
Ordinary download/preview semantics are unchanged.

Sender tests: `node tests/cast-controller.test.cjs` (Node 22+). Browser adapter
checks: `go run tests/cast-browser.go` with Go and Chromium installed.
Neither mocks nor SDK acknowledgments prove rendering on a physical receiver.

## Configuration

Each environment variable also has a kebab-case CLI flag, for example
`POSTGRES_URI_FROM` corresponds to `--postgres-uri-from`.

| Variable | Meaning |
| --- | --- |
| `SERVICE_PORT` | Listener port, default `8080` (`--port`) |
| `ORIGIN` | Required exact public files origin, no path |
| `SHARE_ORIGIN` | Optional exact public sharing origin on a different hostname (`--share-origin`); unset disables sharing |
| `POSTGRES_URI_FROM` | Normal deployment: `http://database-broker:8080/v1/instances/postgres/files/uri` |
| `POSTGRES_URI` | Direct development/recovery override; set exactly one database option |
| `POSTGRES_PASSWORD_FILE` | Optional file overriding the URI's password |
| `IMPORT_SECRETS_DIR` | Optional one-time import of a legacy secret directory (`--import-secrets-dir`) |
| `MAX_UPLOAD_BYTES` | Plaintext per-file limit, default 1 GiB |
| `MAX_CONCURRENT_UPLOADS` | Per-process upload slots, default four |
| `CAST_SHARE_TTL` | Temporary playback lifetime, default `6h`, positive and at most `24h` (`--cast-share-ttl`) |
| `NATS_INSTANCE_FROM` | Optional full broker NATS instance URL for share cache invalidation (`--nats-instance-from`) |
| `MAX_LIST_ENTRIES` | Entries collected per directory, default 10,000 |
| `S3_ALLOWED_PRIVATE_ENDPOINTS` | Comma-separated exact host:port exceptions, empty by default |
| `S3_ALLOW_HTTP` | Default false; HTTP also requires an explicit endpoint exception |

Startup fetches a broker-provisioned database URI with bounded retries, validates
the response, connects, and applies embedded Goose migrations under a PostgreSQL
session lock. Broker errors do not expose credentials or start a partial server.
Files needs no Redis: gateway sessions stay in the gateway; share password sessions use signed cookies.

An authenticated loopback egress proxy inside the process enforces S3 destination
policy for rclone's HTTP clients. It validates DNS results at each new connection,
dials the validated numeric IP, and blocks private/reserved addresses and ports
other than 443 unless explicitly excepted. TLS certificate verification remains
enabled. Broker and PostgreSQL connections do not use this proxy. Do not add
wildcard/private-network exceptions for user-supplied endpoints.

## Using storage

The empty home page offers directory setup when an owned personal or shared
connection is available; it offers connection setup only when none are available.

1. Open Connections. The first connection form appears inline. Once a
   connection exists, use **Add connection** or a card's **Edit connection** to
   open the form in a native dialog. Supply an S3 provider, endpoint, signing region,
   credentials, addressing mode, and an explicit Read-only or Writable choice.
2. Add a directory with its connection, bucket, and optional prefix. It may further
   restrict a writable connection to read-only. Overlapping roots on the same
   connection/bucket are rejected within one user’s mappings; separate provider credentials can still access
   overlapping data outside the application's ownership model.
3. Select Plain S3 or rclone crypt. Writable directories show an upload widget,
   folder creation, and confirmed delete/replace actions. Read-only directories
   omit those controls and reject forged mutation requests server-side.

**Test bucket access** checks read-only listing permission at the chosen prefix,
including any automatic user-ID prefix. An empty or not-yet-created prefix is a
successful check when S3 permits listing it; no directory marker or upload is
required. Missing buckets and denied listing access still fail. The check never
creates objects or verifies upload/delete permissions.

For Backblaze, choose Backblaze B2, use
`https://s3.<your-region>.backblazeb2.com`, and enter that same signing region.
The application key ID is the access key, and the application key is the secret.
Use path-style addressing and a bucket/prefix-restricted key where possible.
Files maps this preset to rclone's generic S3 provider, not its native B2 backend.
Live Backblaze compatibility needs acceptance testing with your disposable keys;
the automated suite runs against an in-memory S3 implementation.

When using crypt, uploads encrypt and downloads decrypt automatically through
rclone. In **Add directory → Encryption → rclone crypt**, set **Encryption
password (rclone password)** and **Salt password (rclone password2, optional)**.
These belong to the directory, rather than the connection. Enter the
original passwords, before rclone obscures them for its config file; leave
password2 empty if the remote has no salt password. Set filename encryption
and matching advanced settings if attaching an existing rclone directory. An
existing encrypted prefix requires a known non-empty decrypted file path to verify the key;
a new prefix must be empty. Plain and crypt data must use separate prefixes.
Crypt failures never trigger a plaintext fallback. The browser sends plaintext
over HTTPS to the service; this is server-side encryption, not browser end-to-end
encryption. Keep an independent copy of crypt passwords/settings for recovery.

Directory location and encryption settings are immutable after creation. Editing
a view only changes its name/read-only restriction. Changing a crypt password
would not migrate existing objects. Make a new mapping for a different setup.
Deleting mappings or connections never deletes bucket contents or recovery secrets.

Select one or more files in **Upload files** to upload them to the current folder,
up to 100 files per request. The configured upload size limit applies to each
plaintext file, not the combined selection. Files stream sequentially without
disk spooling. If a file fails, the request stops and reports how many files
completed; those files remain in storage. Refresh the directory before retrying
the remaining files. Progress and cancellation apply to the whole request;
canceling does not remove files that already completed.

Default uploads reject existing targets, including duplicate filenames in a
selection. The separate single-file replace action requires confirmation.
Advisory locks serialize service writes using physical keys across
replicas; external clients/different connections can race. There is no universal
atomic create-if-absent guarantee. Interrupted uploads can have uncertain completion;
refresh before retrying. Configure provider lifecycle cleanup of abandoned
multipart uploads. Directory deletion is empty-only; bucket deletion is forbidden.

Listings are bounded and paginated 100 entries per page. A directory over the
entry limit produces an explicit error, not a silently truncated view. Refreshes
can re-list remotely. Downloads support one byte range, including through crypt.
Recursive deletion, folder rename/move, moves between root directories,
full-text search, and resumable browser uploads are not supported.

### Renaming and moving files

Browse actions use local line icons with accessible names and hover/focus
tooltips. Rename and Move appear only for files in writable directories; public
shares and read-only connections/directories expose no write controls. Rename
selects the filename stem while keeping the extension visible and editable.
Normal GET forms remain available when opening the action URL directly.

Move opens a native dialog whose folder tree includes the active root and its
descendants. Branches load on demand and obey the ordinary listing limit. The
current folder starts selected, with Move disabled until another destination is
chosen. Create subfolder here creates a single child of the selected folder and
selects it. Names cannot contain separators, traversal components or control
characters. Errors retain the draft and destination; Cancel, Close and Escape
return focus. A successful operation refreshes the source listing with feedback.

GET `/directories/{id}/rename` and `/move` take the source `path`. Their POST
forms require `path` and the mapping `revision`; Rename also takes `name`, while
Move takes the relative `destination` folder (empty for the root).
GET `/directories/{id}/folders?path=...` returns one level of child folders.
POST `/directories/{id}/move-folder` requires `destination`, child `name`, and
`revision`. All use the current owner-scoped mapping and guarded storage client;
there is no destination connection, bucket or root ID parameter.

Rename and Move use rclone's S3/crypt copy support, falling back to a streamed
rclone upload if server-side copying is unavailable. The source is removed only
after copying succeeds. Existing destination files and folders are rejected.
Both physical paths are locked in a consistent order on one PostgreSQL session,
and current access/revisions are rechecked after acquisition. These locks
coordinate Files replicas, not external S3 writers or separately configured
connections. S3 copy/delete is not an atomic rename; use provider versioning and
coordinate external writers as for uploads. A failed source removal reports that
both copies may exist and does not delete the destination to roll back.

Shares remain bound to their existing relative paths: an individual file share
does not follow a rename/move, and folder shares reflect their current contents.



### Fixed buckets and connection actions

Every connection card has **Use connection**, which opens directory setup with
that connection selected. Personal connection setup includes **Fixed bucket
(optional)**. Leave it blank to choose a bucket for each mapping. Shared
connections require an explicit bucket, even when storage limits are unlimited. When set, the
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
Regular users see a shared connection's name, access policy and quotas, with
**Managed by your administrator**. Its provider, endpoint, region, bucket and
physical UUID prefix are omitted from connection/directory pages and browser
data. Administrators retain the full configuration; personal connections keep
their owner-visible details. Relative directory prefixes remain visible and
editable during creation. Shared-directory creation and access tests resolve the
fixed bucket on the server without requiring it in the form.
The directory form previews only the relative path for managed shared
connections, and the effective S3 path for personal connections and administrators.
This limits configuration disclosure; bucket permissions must still deny
unauthorized direct access even when the location is known.

### Optional storage quotas

Administrators can set **Total limit (GiB)** on any shared
connection. Connections with user ID prefixing also support **Storage limit per
user (GiB, optional)**, applying the same individual allowance to every user.
Leave either field blank for unlimited storage at that level. Personal
connections do not have quota settings. Limits are stored as exact integer bytes;
1 GiB is 1,073,741,824 bytes. Positive fractional GiB values are accepted when
they represent an integer number of bytes.

The total covers current object bytes in the connection's entire fixed bucket,
including objects outside attached directory mappings. A per-user limit covers
that user's complete UUID prefix. Overlapping mappings count objects once;
detaching a directory keeps its objects chargeable. Encryption overhead counts;
historical versions and unfinished multipart uploads do not. Credentials must
permit recursive listing of each applicable quota scope. Quotas do not represent
the provider's complete storage bill.

For example, 20 GiB per user and 100 GiB total enforce both limits. Per-user-only
limits impose no common pool ceiling. A common connection without user ID
prefixing has one total limit. Connection cards and directory information show
applicable measured usage and limits. **Size pending** means the baseline or a
recovery scan is incomplete; reads, deletion and operations with no positive byte
growth remain available, but unmeasured growth is rejected until reconciliation.
The elected scheduler checks every minute; large scans and storage outages can
delay completion. Lowering a limit below current usage retains every object and
blocks growth. In-flight reserved capacity is not revoked by a lower limit.

Uploads reserve capacity in PostgreSQL before passing bytes to S3, in bounded
windows with an exact-size fallback near the limit. Reservations cover both the
common pool and the affected user's prefix and coordinate all Files replicas.
Writes through other saved connections to the same recognized physical bucket
also obey its configured quotas; overlapping policies use the stricter limit.
Provider endpoint aliases are distinct namespaces, as for directory accounting.
Replacements charge positive growth relative to the old object's stored size.
Moves reserve space for a full destination copy until source deletion succeeds;
a move can therefore require temporary free capacity despite having zero final
growth. Both copies count if source removal fails.

Quota scope records persist independently of mappings. A pending reservation is
a durable write record, including when its byte amount is zero. Unknown outcomes
invalidate measurements; reservations are never released by elapsed time alone.
The existing River workers reconcile complete raw S3 listings and publish only
with a stable generation and the exclusive bucket publication lock. This prevents
publication during active Files writes, repairs interrupted accounting and
releases recovered reservations. A confirmed S3 write remains successful even if
its accounting update fails; retained reservations protect its capacity until
recovery. Quota metadata shares the existing PostgreSQL database and requires no
new service, volume, credentials or runtime configuration.

S3 and PostgreSQL have no shared transaction. Direct S3 access, another app,
endpoint aliases, old Files replicas and database-session loss during an S3
request remain outside a strict distributed quota guarantee. Reconciliation
repairs drift; provider-side quotas can additionally constrain external clients.
Periodic full scans run on the same daily schedule as directory sizes.

### Upgrading shared connections and enabling quotas

Upgrade every Files replica before enabling quotas. Old binaries cannot enforce
these limits. Back up PostgreSQL before upgrading; the migration is additive and
does not move or remove S3 objects or replace credentials. Quotas default to
unlimited.

Existing shared connections without a fixed bucket remain saved but cannot open
storage until an administrator explicitly selects their bucket. Connections with
mappings in several buckets must first detach incompatible mappings, retaining
all S3 objects, then select a bucket; create separate shared connections for the
other buckets and attach their directories again. No bucket is inferred or
silently chosen. Personal connections retain their optional bucket behavior.

Enabling a quota schedules a new complete baseline. Growth remains blocked while
it is pending. Preserve quota reservations and scopes during normal operation;
do not clear them to free capacity. After a database restore or any manual
accounting repair, stop writers and rebuild quota measurements before admitting
quota-governed writes. Derived byte totals alone are not authorization to release
an unresolved reservation.

Quota regression tests cover concurrent pool reservations, independent user
limits, physical aliases, exact byte conversion, encrypted replacements,
copy/delete failures, detached mappings, retained crash reservations and legacy
multi-bucket upgrades. Browser acceptance covers settings, usage cards and
directory information in English/Hungarian, light/dark, at 320/390/768/1440
pixels, including alignment, overflow, retained drafts and localized validation.
Set `FILES_BROWSER_SCREENSHOTS` to save those production-template fixtures.

## Secret storage and recovery

S3 credentials and rclone crypt passwords are immutable, owner-scoped records in
PostgreSQL's `service_secrets` table. Connection and directory references have
composite foreign keys that bind credentials to the connection creator and crypt
secrets to the directory owner. Connection mappings may reference an owned
personal connection or an administrator-managed shared connection; a locking
database trigger enforces that scope. A PostgreSQL backup
includes both configuration and recovery secrets; there is no runtime secret
volume, host directory, or separately managed encryption key.

Secret values are readable JSONB inside the service's database. No custom
application encryption or reversible obscuring is presented as encryption at rest.
Use the deployment's PostgreSQL storage/backup encryption if desired. Disclosure
of this database includes the S3 credentials and crypt passwords. Rclone crypt
still encrypts file objects in S3; it does not protect against database disclosure.

Never render saved secrets into edit forms. Blank credential fields preserve
existing values; clearing a session token is explicit. Replacements create new
records before updating configuration references. Old/unreferenced records are
retained for in-flight requests and recovery after a mapping is removed. Deleting
configuration never deletes remote objects or their recovery secrets. Clean up
retained records only after confirming that the remote data is recoverable elsewhere.

Replicas share PostgreSQL and need no shared files volume. Keep proxy-to-service
identity trust enforced by network isolation; moving secrets into PostgreSQL does
not change that separate boundary.

### Upgrading an existing file-backed installation

Stop the old files instances and back up their database and secret volume. Start
one new instance with the old volume mounted **read-only**, and set
`IMPORT_SECRETS_DIR` to that mount path (or use `--import-secrets-dir`). The new
migration creates the database store while retaining existing reference IDs.
Startup imports every record, including retained recovery passwords, in a single
transaction and validates the references before listening. Missing files, malformed
records, or conflicts fail startup without committing a partial import or printing
secret values. Repeating the import is safe and never overwrites an existing value.

After successful import, remove the import option and legacy volume mount and
restart normally. Keep the old backup until the new database backup and recovery
paths are verified; the importer never deletes or changes the old files. Fresh
installations do not need this step. `SECRETS_DIR` and `--secrets-dir` are no longer
runtime configuration options. Rolling back to the old binary requires its original
secret volume as well as the appropriate database backup.

## Development and checks

Use Go 1.27. From the parent Razzie Cloud checkout, the root Compose/Caddy stack
provides broker discovery, gateway sign-in, and the files route. For disposable
standalone dependencies, set `TEST_POSTGRES_PASSWORD` and `TEST_S3_PASSWORD`, then
run `docker compose up -d` in this repository against a local Docker daemon.
PostgreSQL is loopback port 55432; the in-memory S3 fixture is API port 59000,
with access key `files-dev`, your test password, and pre-created bucket `files-demo`.
The standalone Compose file only supplies development dependencies, not an
unauthenticated public service. The fixture's objects disappear on restart; it is
implemented in Go with the pinned S3 test library, not an rclone subprocess.

```sh
gofmt -w cmd internal
go build ./...
go vet ./...
TEST_DATABASE_URL='postgres://files_test:LOCAL_PASSWORD@127.0.0.1:55432/files_test?sslmode=disable' go test ./...
TEST_DATABASE_URL='postgres://files_test:LOCAL_PASSWORD@127.0.0.1:55432/files_test?sslmode=disable' go test -race ./...
```

Without `TEST_DATABASE_URL`, PostgreSQL and HTTP workflow integration tests skip.
They require loopback and create/drop random schemas. Other tests run real rclone
against a test S3 HTTP server and check crypt bytes, range reads, wrong keys,
paths, identity, read-only enforcement, database secret persistence, legacy imports,
and discovery failures.
Tests use no production Docker context or cloud credentials.

Build the standalone image with `docker build -t files:local .`. The runtime runs
as UID/GID 10001 and needs no writable persistent filesystem volume.
The Checks workflow runs build, vet, race tests with disposable PostgreSQL, and
an image build. Publish the service commits and tagged image before publishing
a parent pointer or deploying a Swarm release.

## Publish an image

The `Publish image` workflow builds the tagged commit's Dockerfile for
`linux/amd64` and pushes `ghcr.io/razzie-cloud/files:<git-tag>` when a new tag is
pushed to this service repository. Set `RELEASE_TAG` to your chosen release tag,
then run from this directory:

```sh
git tag "${RELEASE_TAG:?Set RELEASE_TAG}"
git push origin "$RELEASE_TAG"
```

The tagged commit must include `.github/workflows/publish-image.yml`. Creating
a new tag through GitHub's release UI also triggers the workflow. Tags in the
parent Razzie Cloud repository do not trigger service builds.

The image tag exactly matches the Git tag, including any `v` prefix; no `latest`
alias is added. Use Docker-compatible tags: 1–128 ASCII letters, digits,
underscores, dots, or hyphens, starting with a letter, digit, or underscore.
Incompatible tags fail before publication.

Authentication uses the built-in `GITHUB_TOKEN` with `packages: write`; no custom
registry secret is needed. Organization policy must allow package creation;
existing packages must grant this repository Actions write access. Set package
visibility to public for unauthenticated pulls, or authenticate deployment hosts.

## Health probes

Internal `GET /healthz` reports process liveness; `GET /readyz` reports readiness
of PostgreSQL.
Both support HEAD and return plain text: 200 on success, 503 when not ready,
and 405 for other methods. Responses use `Cache-Control: no-store` and never
include backend addresses, credentials, or error details.

Readiness checks run immediately in a background worker and repeat ten seconds
after each cycle, with a two-second deadline per dependency. Until the first
successful cycle, after a failed cycle, or once the last result is thirty seconds
old, readiness returns 503. Probes only read cached state; they never query a
backend, provision an instance, or generate request logs. Failed background
checks log dependency failure and recovery transitions without raw backend errors.
User-configured S3 endpoints are not part of service readiness.

Use these endpoints directly on the private backend port. Keep public ingress
and authentication rules in place. Container health checks use `/readyz` on
`SERVICE_PORT` (default 8080).

## Logging

Logs are JSON records written to stderr using Go's `log/slog`. Each record has
`time`, `level`, `msg`, `service`, and a stable `event` name. `LOG_LEVEL` controls
verbosity independently of service configuration: `DEBUG`, `INFO` (default),
`WARN`, or `ERROR`, case-insensitive. Invalid values fail startup.

Operational failures include a generated `request_id` (also returned as
`X-Request-ID`), method, static route template, status, duration in milliseconds,
operation, and a safe `error_kind`. Known database errors include their SQLSTATE;
raw backend error messages and SQL are excluded. Request URLs, query strings,
cookies, bodies, credentials, and panic values are not logged. Panic diagnostics
include code locations only.

Routine requests are quiet at INFO. DEBUG enables request summaries; static
assets and health probes remain quiet. Dependency outages emit one
`dependency.unavailable` WARN and a `dependency.recovered` INFO with outage
duration, rather than repeating a warning every probe cycle. Normal canceled
requests and interrupted client downloads are DEBUG events.

Connection/directory changes, share creation/revocation, and legacy secret
imports produce INFO events with owner/resource IDs or counts. Share IDs are
capability tokens and are excluded, together with object names, bucket names,
prefixes, and remote endpoints. Upload and storage-mutation summaries are DEBUG.
Raw rclone logging remains disabled. The development S3 fixture uses the same
JSON format and `LOG_LEVEL` setting.

## Signed gateway identity

`ACCESS_GATEWAY_URL` / `--access-gateway-url` enables mandatory PASETO validation
on management requests. Fetch keys at startup and on expired/unknown-key use;
never fall back to unsigned headers or stale keys on failure. Use private-network
HTTP or trusted HTTPS discovery. Copy `X-Auth-Request-Token` with UUID/name after
stripping incoming identity. Public capabilities retain capability-only access.
See the gateway [protocol](https://github.com/razzie-cloud/access-gateway/blob/master/docs/reference.md#signed-proxy-identity)
for claims, rotation and cache deadlines.
