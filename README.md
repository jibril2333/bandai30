# Bandai 收藏

A self-hosted collection tracker for Bandai model kits and finished figures.
The catalogue is read from Bandai's own sites and kept up to date
automatically; each account records what it owns, wants or has on order.

One Go binary with the web client built in, a SQLite database and a folder of
photos. The interface is in Chinese; product names are Japanese, as published.

| Family | Collections | Source |
|---|---|---|
| 30 Minutes | 30MS, 30MP, 30MM, 30MF | bandai-hobby.net |
| ガンプラ | GUNPLA (HG, MG, MG Ver.Ka, MGEX, MGSD, RG, PG) | bandai-hobby.net |
| キャラクタープラモデル | キャラプラ (Figure-rise Standard, Entry Grade and others) | bandai-hobby.net |
| Tamashii Nations | METAL BUILD, 解体匠機 | tamashiiweb.com |

## Running it

```sh
docker run -d --name bandai30 -p 3010:3010 \
  -v /path/to/data:/data --user "$(id -u):$(id -g)" \
  ghcr.io/jibril2333/bandai30:latest
docker logs bandai30     # the administrator's password, printed once
```

Then open `http://localhost:3010`. No configuration and no seed database are
needed: with an empty data directory the program creates the database and reads
the catalogue in the background. Items appear as they are read.

`docker-compose.yml` builds from source for development, and
`docker-compose.nas.yml` runs the published image on a server. Without Docker:

```sh
go build -o bandai30 ./cmd/bandai30
./bandai30 -addr 127.0.0.1:3010 -data ./data
```

The data directory must be on a local disk. SQLite relies on POSIX file locks,
which network shares and the bind mounts of Docker Desktop for Mac do not
implement faithfully; the latter have corrupted this database before.

### Configuration

Everything that is adjusted in use is on the **settings page**: refresh
intervals, notifications, backups, accounts. The environment holds only what
the program needs in order to start.

| Variable | Meaning |
|---|---|
| `BANDAI30_ADDR` | listen address; `0.0.0.0:3010` |
| `BANDAI30_DATA` | data directory; `/data` in the image |
| `BANDAI30_ADMIN_USER` | name of the administrator created on first start; default `admin` |
| `BANDAI30_ADMIN_PASS` | its password; unset means a random one, printed once in the log |
| `BANDAI30_NO_AUTH` | `1` turns login off and makes **everyone who can reach the address an administrator**; only behind a trusted network layer |
| `TZ` | time zone; `Asia/Tokyo` |

The image carries [Homepage](https://gethomepage.dev) labels for its group,
name and icon. Set `homepage.href` on the container to the address of the site.

## Marks

An item has one status: 未拥有, 想要, 未到货, 未拆, 在做 or 已完成 (已开封 for
finished figures). 未到货 means paid for but not delivered; it is counted
separately and not as 已拥有.

Official data cannot be edited, and items cannot be added by hand. An account
adds its own status, Chinese name, notes, cover and photos, which a refresh
never touches.

**我的照片** holds photos taken by the account. They come first in the item's
gallery, and the grid marks the items that have any. Only uploaded files are
accepted, not remote addresses. Removing a photo keeps the file, because a
cover may still use it.

## Refreshing

| | Reads | Default |
|---|---|---|
| **增量** | the brand listings, and the gallery of any item without one | weekly |
| **全量** | the same, and the detail page of every item | monthly |

Both update names, prices, release dates and categories. The full pass also
re-reads every gallery, one detail page at a time, and therefore takes far
longer. Whichever falls due first runs; a full pass resets both clocks. The
schedule counts from the last run recorded in the database, so restarts do not
postpone it, and a run missed while the machine was off follows shortly after
it returns.

**检查更新** and **全量** start a refresh by hand, for one collection or for
all of them. Only one refresh runs at a time.

- **Covers** are the first picture of the gallery. Bandai shows a brand logo
  until a product has been photographed; a cover shared by several items is
  recognised as such a placeholder and replaced once the real photo appears.
- **新商品** marks items added within the last 7 days, counted from the day
  they entered the catalogue. The first import of a collection is excluded.
- **作品** lists which work an item belongs to, as indexed by Bandai.
- Items that Bandai no longer lists but still has a page for can be fetched
  one by one: `bandai30 -fetch-item "30MM:01_5078"`.

### Notifications

With an [ntfy](https://ntfy.sh) topic on the settings page, a scheduled refresh
sends one message with the new items and the changes in name, price and release
date. A failed backup is reported as well. A token is needed only for reserved
topics and for servers that require one.

### Adding a collection

A collection is an entry in `DefaultCollections` in `internal/store/seed.go`:
a scraper (`bandai-hobby` or `tamashii`) and one or more brand slugs.
`bandai-hobby` reads `bandai-hobby.net/brand/<slug>/`; `tamashii` uses the
search API of `tamashiiweb.com`, whose brand slugs are listed at
`/api/site-item/search_attr.php`.

## Accounts

| | Visitor | Account | Administrator |
|---|---|---|---|
| Browse, search and filter the catalogue | ✓ | ✓ | ✓ |
| Status, notes, Chinese names, photos | – | own only | own only |
| Refresh, notifications, backups, invites, deleting items | – | – | ✓ |

**First sign-in.** With no accounts in the database, startup creates an
administrator. Its password is `BANDAI30_ADMIN_PASS` if set; otherwise a random
one is generated and printed **once** in the log:

```sh
docker logs bandai30 | grep -A4 已创建管理员账号
```

Change it on the settings page, where a passkey can be added as well. There is
no default password: the image is public, and a known default on a public
address is the first thing anyone tries.

**Adding people.** Registration needs an invite. An administrator generates a
link on the settings page; it creates one ordinary account and then stops
working.

**Forgotten password.** Prints a new random one and signs the account out
everywhere:

```sh
docker exec bandai30 bandai30 -reset-password <username>
```

**Passkeys** are offered only over HTTPS or on `localhost`, and never on a bare
IP address — a browser rule. They are bound to the hostname they were added on.
Behind a proxy, the original `Host` and `X-Forwarded-Proto` have to be passed
through (Cloudflare Tunnel does both).

Sign-in attempts are limited to 5 failures per 15 minutes, counted per username
and per address. Uploaded photos are served only to the account that uploaded
them; an administrator cannot open them in the app, though a backup of the
database does contain every account's records.

**Upgrading from a version without accounts.** Marks used to be stored in the
item table itself. The first start moves them to a per-account table, after
taking a snapshot into `data/backups/`, and assigns them to the administrator.

## Data and backups

```
data/
├── bandai30.db   # SQLite in WAL mode
├── backups/      # snapshots of the database
└── photos/       # official pictures and uploads
```

These files are the entire state. The database is copied daily, and 14 copies
are kept; both numbers are on the settings page, where copies can also be made
and downloaded. Every copy is opened and checked, and discarded if it is not
intact.

The copies are on the same disk as the database, so an occasional download is
advisable. `photos/` is not part of them: official pictures can be read again,
**uploads cannot** and need a backup of the folder.

## API

**Public.** With a session, the catalogue routes also carry that account's marks.

| Endpoint | Notes |
|---|---|
| `GET /api/health` | `{ok, version}` |
| `GET /api/auth/me` | `{username, admin, noAuth}`; an empty username is a visitor |
| `POST /api/auth/login` | `{username, password}` |
| `POST /api/auth/logout` | |
| `POST /api/auth/register` | `{invite, username, password}` |
| `POST /api/auth/passkey/begin`, `/finish?id=` | sign in with a passkey |
| `GET /api/items?series=&q=&...` | filter list; `new=1` keeps the items added in the last 7 days |
| `GET /api/items/{id}` | with the gallery |
| `GET /api/collections` | each with the photos of its latest three products |
| `GET /api/stats` | |
| `GET /api/categories?series=`, `/api/franchises?series=` | |
| `GET /photos/{name}`, `/photos/thumb/{name}` | uploads only to their owner, 404 otherwise |

**Signed in.** Everything here reads and writes the caller's own records.

| Endpoint | Notes |
|---|---|
| `PUT /api/items/{id}` | `status`, `nameZh`, `notes`, `photoUrl`; absent fields keep their value, official fields are ignored |
| `POST /api/upload` | multipart file → photo URL |
| `GET`, `POST /api/items/{id}/photos` | attach takes an uploaded path only |
| `DELETE /api/items/{id}/photos/{photoID}` | detach one |
| `GET /api/export` | catalogue and own marks as JSON |
| `PUT /api/account/password` | `{current, next}`; ends all other sessions |
| `GET /api/account/passkeys`, `POST .../begin`, `POST .../finish?id=&label=`, `DELETE .../{id}` | |

**Administrators.**

| Endpoint | Notes |
|---|---|
| `POST /api/scrape`, `/api/scrape/{slug}` | start a refresh |
| `GET /api/scrape/status` | progress of the current run |
| `POST /api/franchises/refresh` | re-read which work each item belongs to |
| `GET`, `PUT /api/settings` | never returns the ntfy token; omit `ntfyToken` to keep it |
| `POST /api/settings/ntfy-test` | send one notification with the stored config |
| `GET`, `POST /api/backups`, `GET /api/backups/{name}` | list, take, download |
| `POST /api/import` | restore an export; marks become the caller's |
| `DELETE /api/items/{id}` | removes it from the catalogue; marks are kept |
| `GET`, `POST /api/invites`, `DELETE /api/invites/{code}` | |

## Deployment

A push to `main` builds the image for amd64 and arm64 on GitHub's runners,
publishes it to GHCR and, over Tailscale, asks the watchtower on the server to
pull it. The workflow then waits until `/api/health` reports the commit it
built and checks that the catalogue is not empty.

Nothing in this repository runs on the server except the finished image. The
repository is public, and a self-hosted runner would execute whatever a
workflow contains on the machine that holds the data.

For access from outside, point a Cloudflare Tunnel or another reverse proxy at
port 3010.
