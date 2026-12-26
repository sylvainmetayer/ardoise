# Ardoise

**English** · [Français](README.fr.md)

[![CI](https://github.com/sylvainmetayer/ardoise/actions/workflows/ci.yml/badge.svg)](https://github.com/sylvainmetayer/ardoise/actions/workflows/ci.yml)
[![License: AGPL-3.0](https://img.shields.io/github/license/sylvainmetayer/ardoise)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/sylvainmetayer/ardoise)](go.mod)
[![Image](https://img.shields.io/badge/image-ghcr.io-blue?logo=docker)](https://github.com/sylvainmetayer/ardoise/pkgs/container/ardoise)
[![Site](https://img.shields.io/badge/site-ardoise.sylvain.dev-blue)](https://ardoise.sylvain.dev/en/)

A small server to share expenses within a group of friends or a household, without
Nextcloud. It answers the API of Cospend 4.3.0, so the Android app MoneyBuster keeps
working: change the server address and that is all.

**[Try the demo](https://demo-ardoise.sylvain.dev)**: no account, made-up data, reset every hour.

![The expenses of a project](site/src/images/depenses-en-sombre.webp)

## Why

The author is leaving Nextcloud, and [Cospend](https://github.com/julien-nc/cospend-nc)
(by Julien Veyssier) does not live without it. Ardoise is a standalone server, one Go
binary and one SQLite file, that speaks the same API, so
[MoneyBuster](https://f-droid.org/packages/net.eneiluj.moneybuster/) (also by Julien
Veyssier, [sources](https://gitlab.com/eneiluj/moneybuster)) can be pointed at it. The
code was written from scratch from the behaviour of Cospend's API; none of Cospend's
code was reused. Many thanks to Julien Veyssier for both tools.

What it does, briefly: projects (which can be archived), your own categories and payment methods, expenses with custom splits, balances and a
settlement plan, shares by account and guest links, one photo or PDF attached to an expense, statistics, CSV export, full JSON
export and import of a project, recurring
expenses, ntfy notifications, French and English. The tour with screenshots is on
**[ardoise.sylvain.dev](https://ardoise.sylvain.dev/en/)**.

## Try it locally

Get the binary (static, Linux, macOS and Windows) from the
[releases page](https://github.com/sylvainmetayer/ardoise/releases/latest), or with
[mise](https://mise.jdx.dev):

```sh
mise use -g github:sylvainmetayer/ardoise
ardoise version
```

Then start it:

```sh
ardoise serve -db ardoise.db -dev-user alice
```

Or build it with Go (version in [`go.mod`](go.mod)):

```sh
go build -o ardoise .
./ardoise serve -db ardoise.db -dev-user alice
```

Then open <http://localhost:8080>. The server creates `ardoise.db` and listens on
`:8080` (`-addr` to change it). Quick check: `curl localhost:8080/status.php` answers
with a JSON document, `/projets` with the project list.

With Docker (not tested for this README, written from the `Dockerfile`):

```sh
docker run --rm -p 8080:8080 -v ardoise:/data ghcr.io/sylvainmetayer/ardoise:main \
  serve -db /data/ardoise.db -dev-user alice
```

The image is built by the CI on every push to `main` (a release tag adds its version numbers to it). It runs as uid 65532, without a
shell; the database lives in the `/data` volume.

**`-dev-user` turns authentication off**: everybody who reaches the port is `alice`.
It is for a trial on your own machine. Never expose it. Ardoise has no login page of
its own; for a real use, put it behind an authentication proxy (next sections).

## Install with Docker

Image: `ghcr.io/sylvainmetayer/ardoise`. Pin a version: `0.17.3` (exactly that release) or
`0.17` (the latest fix of that line); `latest` is the latest release; `main` is the latest build of
the main branch, and `sha-<commit>` pins one build. One volume, `/data`, holds the SQLite database; the server
listens on port 8080. Bind the port to the proxy only, and keep the volume on a disk
that is backed up (uid 65532 must be able to write to it, `chown 65532` for a bind mount):

```sh
docker run -d --name ardoise --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -v ardoise:/data \
  ghcr.io/sylvainmetayer/ardoise:0.17.3 \
  serve -db /data/ardoise.db -web-user-header Remote-User \
  -client-ip-header X-Forwarded-For -public-url https://ardoise.example
```

**Upgrade and roll back.** Change the tag and recreate the container; the server brings the
database up to date when it starts (it adds tables and columns, never removes or rewrites any).
It stores no schema version and has no guard against an older server: to go back, put the
previous tag again, nothing else. An older server ignores what a newer one added (budgets,
repeat skips, ticket totals...), so those data are not shown and not updated there, and are
still in the file when you upgrade again. A fresh database made by the current code opened
without error with 0.16.0 and 0.1.0 (a trial, not a guarantee for every older version). Before a
version whose notes say the database changes, **copy the `/data` volume** (database and `pieces/`)
with the container stopped: it is the only sure way back.

Releases and binaries carry a provenance attestation: `gh attestation verify <file> --repo sylvainmetayer/ardoise`
(for the image: `gh attestation verify oci://ghcr.io/sylvainmetayer/ardoise:0.17.3 --repo sylvainmetayer/ardoise`).

Giving a command replaces the image's default one, so `-db /data/ardoise.db` must be
repeated. Options of `serve`:

| Option | Role | Default |
|---|---|---|
| `-db` | SQLite file (created if missing) | `ardoise.db` |
| `-addr` | listen address | `:8080` |
| `-public-url` | address seen from outside, for guest links, QR codes and ntfy links | none |
| `-web-user-header` | header in which the proxy writes the signed-in user | none |
| `-client-ip-header` | header carrying the client address (its last value is used), for the limit on failed attempts | the connection's address |
| `-tz` | time zone of the dates shown and entered | `Europe/Paris` |
| `-ntfy-lang` | language of the ntfy notifications, `fr` or `en` | `fr` |
| `-ntfy-url` | address of the ntfy topic to notify (token in `ARDOISE_NTFY_TOKEN`) | none |
| `-oidc-issuer`, `-oidc-client-id` | OpenID Connect provider and public client (PKCE, no secret) for the app's login; its username is the Ardoise account | none |
| `-demo` | demonstration server open to everybody: refuses attachments and file import | everything accepted |
| `-dev-user` | account used for the web with no proxy: **no authentication at all**, your own machine only | none |

**Update**: back up the database, pull the new image, recreate the container. The
database schema is brought up to date at start. **Backup**: the database is in WAL mode,
so copying `ardoise.db` alone while the server runs can miss recent writes. Either stop
the container and copy the whole volume, or run `sqlite3 ardoise.db ".backup 'copy.db'"`
on the file from the host. Attachments (one photo or PDF per expense, 10 MB at most) are
files in a `pieces` folder next to the database, so the same volume: back that folder up
together with the database. At start-up, a file no expense points to is moved to `pieces/orphelins`, never deleted: empty it by hand. A project's JSON export (settings, section "Records") is
handy to move or archive one project, but it leaves out guest links, app passwords and
shares, and the attachments: it is not a backup.

The same import form on `/projets` also reads a CSV export from **IHateMoney** or from a
**Splitwise** group ("Export as spreadsheet"); the format is recognised by the header row.
The file name becomes the project name. A CSV import leaves out what the files do not
carry or Ardoise cannot hold: several currencies (the file is refused), comments, payment
methods and recurrence. IHateMoney only writes the weight of people who paid: the others
get weight 1, to fix in the settings if needed. Splitwise unequal splits become one expense per debtor, and an
expense with several payers is split into one expense per payer and debtor, so the
balances are exact but the original expense lines are not kept. The conversion is refused if the
balances recomputed by Ardoise differ from the file's. The formats were written from the
public sources of both tools, not tested on a real export.

## Behind an authentication proxy

```sh
./ardoise serve -db ardoise.db -web-user-header Remote-User \
  -client-ip-header X-Forwarded-For -public-url https://ardoise.example
```

- `-web-user-header`: the header in which the proxy writes the signed-in user. Ardoise
  trusts it blindly, so the proxy must strip it from client requests and be the only
  way to reach Ardoise. If Ardoise can be reached directly, anybody can send that header
  and be anybody, administrators of every project included: bind it to the proxy only.
- `-client-ip-header`: header carrying the client address, used to limit failed
  attempts (10 per address in 10 minutes, an IPv6 range of /64 counting as one
  address). Only behind a trusted proxy.
- `-public-url`: the address seen from outside, for guest links and notifications.
- `-ntfy-url` (token in the `ARDOISE_NTFY_TOKEN` variable) and `-tz` are optional.

MoneyBuster signs in with an **app password**, created from the "My account" page
(`/compte`) or from the command line, shown only once:

```sh
./ardoise app-password -db ardoise.db <account> [label]
# in the container: docker exec <container> /ardoise app-password -db /data/ardoise.db <account> <device>
```

In MoneyBuster, add an account by address (not "via the Nextcloud app") with the
server address, the account name and that password.

Two other ways to connect MoneyBuster, both from the web interface:

- **Guest link as a QR code**: in a project's settings, each guest link also shows a
  `cospend://` link and a QR code (only if `-public-url` is set). In MoneyBuster, scan it
  (new project, scan a QR code) or tap the link: the phone joins the project with that
  link's rights, without an account. The link is the secret, so keep the QR code to the
  person it is for.
- **Built-in web login**: in MoneyBuster, add an account by address and use the web
  login. The app opens `/index.php/login/flow`, which asks "connect MoneyBuster to the
  account X?" and, on approval, creates an app password named "MoneyBuster, <date>"
  (listed and revocable in `/compte`) and hands it to the app.

These paths must reach Ardoise **without** going through the proxy's sign-in, since
they have their own authentication: `/status.php`, `/ocs/v2.php/cloud/capabilities`,
`/ocs/v2.php/apps/cospend/api/v1/*`, `/index.php/apps/cospend/api/ping`,
`/index.php/apps/cospend/api/projects/*` and `/index.php/apps/cospend/apiv2/projects/*`
(guest links read by MoneyBuster), `/i/*` (guest links in a browser) and `/static/*`
(`/robots.txt` may stay open too).
Everything else, including `/index.php/login/flow` and the QR code images
(`/p/*/liens/*/qr.png`), stays behind the sign-in.

A guest link's token is part of the address: Ardoise keeps it out of its own log, but the
proxy's access log holds it. A link, whatever its level was in Cospend, can add expenses
at most.

## Moving your data from Cospend

This assumes Nextcloud's MariaDB runs in a Docker container (`nextcloud_db` by
default) and that you run the script on its host. Nothing is written to Nextcloud.

1. Export, read-only (the file holds every expense: keep it private). The container
   name is the optional argument; the script reads `MYSQL_ROOT_PASSWORD` and
   `MYSQL_DATABASE` from the container's environment.

   ```sh
   scripts/export-cospend.sh [container] > export.txt
   ```

2. Split the export into one file per table (needs Python 3):

   ```sh
   python3 scripts/split-export.py data < export.txt
   ```

3. Import:

   ```sh
   ./ardoise import-cospend -db ardoise.db data
   ```

   `-replace` replays the import over projects already present.

The import keeps Cospend's identifiers, then checks the balances of **every project**
against balances the export computed in SQL, independently, in Nextcloud's database.
If one project differs, the command fails and the import is cancelled (the database
is emptied of its projects): fix the export and replay it.

## Limits

A young personal project, used by its author's household.

- No local accounts: identity comes from the authentication proxy, and MoneyBuster
  uses app passwords tied to that identity.
- The web interface works in euros only.
- No federation between servers.
- Amounts and weights are floating-point numbers, as in Cospend; rounding happens only
  when displaying. Balances use the member's current weight, so changing a weight
  recomputes the past.

## MCP server, for an assistant

Ardoise answers the [Model Context Protocol](https://modelcontextprotocol.io) at
`/api/v1/mcp` (Streamable HTTP, no session), so that an assistant can read the projects,
balances and expenses, and add an expense. It cannot change or delete anything. With Claude
Code:

```sh
claude mcp add --transport http ardoise https://ardoise.example/api/v1/mcp \
  --header "Authorization: Bearer <token>"
```

The token is an app password from the "My account" page: it opens every project of the
account. To open a single project, read-only if you wish, use the token of a guest link
instead (the end of its address). What the assistant reads (names, labels, comments,
amounts) goes to the company that runs it. By default there is no OAuth sign-in: the
client sends a header (see below for the OAuth option).

claude.ai custom connectors work this way. According to the official documentation, request headers
are offered on every plan (Free, Pro, Max, Ultra, Team, Enterprise) and `authorization` is among the
names accepted by default ([add a connector](https://claude.com/docs/connectors/custom/add-unlisted),
[connector authentication](https://claude.com/docs/connectors/building/authentication)). The phone
does not add the connector ("Claude Desktop and web remain the primary path"): add it on the web, and
it is available in the mobile app at the next login.

1. On claude.ai, "Customize" > "Connectors" > "Add custom connector": address
   `https://ardoise.example/api/v1/mcp`, no sign-in.
2. Under "Request headers": name `authorization`, value `Bearer <token>`, required. Type the word
   `Bearer` and the space: Claude sends the value as is.

Calls come from Anthropic's servers, not from the device: Ardoise must answer from the Internet on
port 443, and `/api/v1/*` must be neither behind a sign-in wall nor limited to some countries. The
token is kept by Anthropic; to cut the access, delete it in Ardoise's own "My account" page. On a Team or Enterprise
plan everyone shares the token entered: one connector per person. Not tried end to end with
Ardoise (it needs a public instance).

### Sign-in by OAuth (optional)

Instead of a header, a client can sign in the way the MCP authorization specification describes
(protected resource metadata, RFC 9728; authorization server metadata, RFC 8414; dynamic client
registration, RFC 7591; PKCE `S256`; `resource` parameter, RFC 8707). It is off by default:
start the server with `-mcp-oauth` and `-public-url https://ardoise.example` (the address seen from
outside, no path, https). Then in claude.ai add the connector with the address
`https://ardoise.example/api/v1/mcp` and leave its sign-in on OAuth: "Connect" opens the consent page
(`/compte/autoriser`), where you choose read only or read and add, and the assistant then
shows in "My account" under "Connected assistants", where "Remove" cuts its access at once.

- The consent page is a page of the site, so it stays behind the authentication proxy. These must reach
  Ardoise **without** the proxy's sign-in: `/api/v1/*` (already the case for the app),
  `/.well-known/oauth-protected-resource` and `/.well-known/oauth-protected-resource/*`, and
  `/.well-known/oauth-authorization-server`.
- Return addresses are limited to `https://claude.ai/api/mcp/auth_callback` and `http://localhost`,
  `127.0.0.1` or `[::1]` with a port (Claude Code, test tools). Public clients only, no secret; a
  client registered by anyone can only ever send the person back to one of these addresses.
- The access token lasts one hour, the refresh token 90 days, replaced at each refresh: replaying an
  old one cuts the access (it was copied). Both are kept hashed. A token is only valid on
  `/api/v1/mcp`, for the resource it was issued for. At most 20 accesses per account.
- Registrations and failed exchanges are limited to ten per ten minutes and per address.
- The manual token above keeps working. No Client ID Metadata Document: the server would have to
  fetch an address chosen by the caller.

## API

Beside the Cospend API, Ardoise has its own under `/api/v1`, described in
[`api/openapi.yaml`](api/openapi.yaml): identity, list of projects, sync of a project,
creating and changing an expense, its attachment. It will serve the Android app
([issue 5](https://github.com/sylvainmetayer/ardoise/issues/5)). The token
(`Authorization: Bearer …`) is an app password or the token of a guest link that has no
password. Behind an authentication proxy, `/api/v1/*` must reach Ardoise without going
through the proxy's sign-in.

With `-oidc-issuer` and `-oidc-client-id` (a public client, PKCE, no secret, declared at an
OpenID Connect provider), the app can also sign in through that provider: it hands its code
to `/api/v1/auth/oidc`, the server redeems it itself and returns an app password. The
provider's username is the Ardoise account, like the proxy's header on the web: both must
give the same name.

Without a provider, the app offers "Sign in through the website": it opens `/compte/appli`
in the browser, the person signs in as on the website and confirms, and the app gets a
one-time code it redeems at `/api/v1/auth/code`. Signing out in the app removes its app
password from the server (`DELETE /api/v1/token`).

The API also manages the project: create one, add or change its persons, create and remove
its guest links, set its caps per category. Sharing a project with another account and
changing an access level stay on the website. An ntfy notification carries an "Appli" button
that opens the project in the Android app.

### The Android app

The app (`android/` folder, Android 13 or later) keeps a copy of the projects on the phone: it
reads and takes entries without a network, and sends them when the connection is back. It only
talks to an Ardoise server over HTTPS.

It also sends what is waiting and refreshes its widget in the background, about every six hours,
and can ask for the fingerprint or the code of the phone on opening ("Lock the app", under the list of
projects); the background work has its switch there too and resumes after a restart. A guest link
can be shown as a QR code and read live from the first screen, which needs the camera permission
(also asked before photographing an attachment).

In the entry by items, a photo of a receipt fills the list of items: it is read on the phone by two
PP-OCRv5 models run by ONNX Runtime, built from source without its telemetry
([`android/ocr`](android/ocr/LISEZMOI.md)), and nothing goes over the network. Lines are to be checked
before saving; the app says when they do not add up to the total of the receipt. This makes the APK
20 MB, for 64-bit ARM phones only (no x86 Chromebook).

Each version is a GitHub release named "Ardoise Android X.Y.Z" (tag `android-vX.Y.Z`) with its
signed APK `ardoise-X.Y.Z.apk` and a `checksums.txt`. To install it and keep it up to date with
[Obtainium](https://obtainium.imranr.dev/):

1. "Add app", address `https://github.com/sylvainmetayer/ardoise`.
2. In "Filter release titles by regular expression", enter `^Ardoise Android`: the server
   releases (`vX.Y.Z`) are then ignored.
3. Add, then install. Obtainium will offer the next versions.

Without Obtainium, download the APK from the release and open it. Every version is signed with
the same key: a new one installs over the old one and loses nothing.

On first launch, give the server address, then pick the sign-in it offers, or paste a guest link.

## Development

```sh
go test ./...
gofmt -l .      # must print nothing
```

The CI runs `gofmt`, `go vet` and `go test -race`, then builds and publishes the
image. The presentation site (Eleventy, French and English) is in [`site/`](site/README.md).

## License

AGPL-3.0, see [`LICENSE`](LICENSE).
