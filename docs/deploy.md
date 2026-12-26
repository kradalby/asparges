# Deploying asparges

`asparges` runs as one systemd unit from this flake's NixOS module,
`nixosModules.default`.

```
visitor ──▶ TLS proxy ──▶ listenAddr                       public site
admin   ──▶ tailnet ──▶ tsnet node <hostname>:80/443       /admin/, /static/, /img/, kra's /metrics, /debug, …
state: /var/lib/asparges/{asparges.db, originals/, variants/, image.key, tmp/, tsnet/, calendar.json}
```

- The public listener is plain HTTP; a proxy in front terminates TLS. Uploads
  go over the tailnet, never through it, so it needs no body-size setting.
- The admin answers only on the tsnet node, and only to callers with the app
  capability `kradalby.no/cap/asparges` = `{"admin": true}`; see
  [Admin access](../README.md#admin-access).
- The service makes no backups. The host does; see
  [Backups and restore](#backups-and-restore).
- `MemoryMax` covers the server and two vips children. A child the kernel
  kills at the cap fails its photo, not the site.
- vips runs as the service's user, in the unit's sandbox and without
  capabilities. Only admins can hand it a file.
- A crop is not redaction: whoever has the address of one size of a crop can
  get its other sizes, and a photo shown whole anywhere is public whole.
  Delete a photo that must not be seen.

## Module options

Every `asparges serve` flag is an option:

| Option             | Default                      |                                                                                                                        |
| ------------------ | ---------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `enable`           | `false`                      |                                                                                                                        |
| `package`          | built on the host's nixpkgs  | Must find `vips`; the flake's binary carries it. Needs Elm 0.19.2 in that nixpkgs, else the flake's `packages`.        |
| `user`, `group`    | `asparges`                   | Created by the module. Do not define them again.                                                                       |
| `dataDir`          | `/var/lib/asparges`          | Must be under `/var/lib`.                                                                                              |
| `listenAddr`       | `127.0.0.1:8090`             | Public site; the vhost proxies here.                                                                                   |
| `baseURL`          | `https://aspargesgaarden.no` | Canonical links, sitemap, share images. No trailing slash.                                                             |
| `hostname`         | `asparges`                   | tsnet node name.                                                                                                       |
| `tailscaleKeyPath` | `null`                       | Auth key file, read through `LoadCredential` (no owner needed). Joins while `tsnet/` is empty; must exist while set.   |
| `environmentFile`  | `null`                       | Alternative: `TS_AUTHKEY=…` in an env file.                                                                            |
| `noindex`          | `false`                      | `X-Robots-Tag: noindex`, `robots.txt` disallows all, IndexNow off.                                                     |
| `umamiSiteId`      | `null`                       | Unset: no tracker and no Umami origin in the CSP.                                                                      |
| `calendarURL`      | `null`                       | Public iCal feed of the booking calendar (Google's "public address in iCal format"). Use only with `caldavFile` unset. |
| `caldavFile`       | `null`                       | Path to a private JSON file for [the booking calendar](#the-booking-calendar), read through `LoadCredential`.          |
| `logLevel`         | `info`                       |                                                                                                                        |

```nix
services.asparges = {
  enable = true;
  package = inputs.asparges.packages.${pkgs.stdenv.hostPlatform.system}.default;
  tailscaleKeyPath = config.age.secrets.asparges-tskey.path;
};
```

If the host snapshots the database as root, run that job after
`asparges.service`: first, it leaves root-owned `-wal` and `-shm` files the
service cannot write.

## The booking calendar

Choose one source. Leave both unset to hide the calendar.

- For a public feed set `calendarURL` to the iCal address.
- For CalDAV set `caldavFile = config.age.secrets.asparges-caldav.path;`.
  Give a dedicated account read access only to the booking calendar. Keep
  the following JSON in the encrypted secret. Use the final HTTPS collection
  address since the reader refuses redirects.

```json
{
  "url": "https://mail.example.test/dav/cal/owner@example.test/bookings/",
  "username": "reader@example.test",
  "password": "<reader app password>"
}
```

The service requests dates, status and recurrence fields with a CalDAV
`REPORT`. A partial response fails the read. Stalwart hides confidential
events from shared readers, so keep bookings visible to the reader. Before
changing sources, compare the occupied dates the reader sees with the
owner's calendar, including moved and cancelled bookings.

No calendar, and an alert, is better than a wrong one. The service reads the
feed every 5 minutes and keeps the last whole read in `calendar.json`. While
that read is under 30 minutes old, `/kontakt` shows the calendar and
`/llms.txt` the free weekends. Older, or never read, `/kontakt` asks the
visitor to call and `/llms.txt` leaves the weekends out. An open tab follows
the same deadline.

A read takes the whole feed or fails:

- What the reader does not understand fails the read, with the event named in
  the journal (`calendar: read failed … event UID …`). Change that event in
  the calendar, and the next read takes it.
- What can be read in two ways is read as taken. An event marked "free" is a
  booking too; only a cancelled one is not.
- Repeats are expanded in the binary, by day, week, month and year, with
  exceptions and moved times. The rarer rules (`BYSETPOS`, `BYWEEKNO`,
  `BYYEARDAY`, `EXRULE`, "this and following") fail the read; Google's
  calendar writes none of them.

A feed with far fewer bookings than before is accepted, since cancellations
are real; an alert asks a person to look.

## Releases

- A release that changes `images.PipelineVersion` builds every size of every
  photo again at start. Until a photo's sizes exist, its pictures are missing
  on the pages, so deploy it when nobody needs the site.
- A release that changes `db/schema.sql` migrates the database at start, and
  the previous binary then refuses to open it. Take a copy of the database
  first: rolling back means restoring it.

To give every photo a new address, which breaks links to the old ones, stop
the service, delete the fingerprint and start it again; if the key is lost
or damaged, remove it and `variants/` too:

```bash
sqlite3 /var/lib/asparges/asparges.db "DELETE FROM settings WHERE name = 'image_key_fingerprint'"
```

## Backups and restore

Back up the data directory, with a safe copy of the live database (litestream,
or `VACUUM INTO`) instead of its files, and without `tmp/`.

`asparges.db`, `originals/` and `image.key` bring everything back:

- The database must not be newer than `originals/`: a photo it names without
  its original is lost.
- `image.key` is the secret in every photo's address, and the database records
  its fingerprint. Without the key that belongs to the database, the service
  refuses to start.
- `variants/` saves building every size again.
- `tsnet/` is the node's identity; without it the node needs a new auth key.

Remove the replaced database's `-wal`, `-shm` and litestream state before the
first start: a `-wal` left beside a restored database is replayed into it.
Start the service before litestream, and reload every open admin tab, since a
tab from before the restore can save over the wrong event.

With photos in `originals/`, the service starts only on a database that names
photos, so a lost database never becomes an empty site.

## Monitoring

Metrics are on the tsnet node at `http://<hostname>/metrics`, beside the Go
runtime's:

| Metric                                              |                                                                 |
| --------------------------------------------------- | --------------------------------------------------------------- |
| `asparges_images_failed_photos`                     | Photos whose last preparation failed, until a retry succeeds.   |
| `asparges_images_queue_length`                      | Photos waiting for their sizes; returns to 0.                   |
| `asparges_images_variants_built_total{kind,format}` | Size files written.                                             |
| `asparges_images_build_seconds{kind}`               | Time to build one photo's sizes of one kind.                    |
| `asparges_bot_requests_total{agent,purpose}`        | Search and AI crawlers.                                         |
| `asparges_referrals_total{source}`                  | Visits from search engines and AI answers.                      |
| `asparges_indexnow_submissions_total{result}`       | IndexNow pings (off with `noindex`).                            |
| `asparges_http_requests_total{code}`                | Public requests answered, by status code.                       |
| `asparges_http_request_duration_seconds`            | Time to answer a public request.                                |
| `asparges_calendar_reads_total{result}`             | Reads of the booking calendar: `ok`, `fetch_failed`, `refused`. |
| `asparges_calendar_last_read_timestamp_seconds`     | Last whole read of the calendar in use; 0 is never.             |
| `asparges_calendar_shown`                           | 1 while `/kontakt` shows the calendar, 0 while it is hidden.    |
| `asparges_calendar_events`                          | Bookings (events not cancelled) in the calendar in use.         |
| `asparges_calendar_taken_dates_ahead`               | Taken days from today on in the calendar in use.                |
| `asparges_calendar_taken_dates_lost_total`          | Taken days ahead that reads took away; a passed day is none.    |

The `asparges_calendar_*` metrics exist only where `calendarURL` or `caldavFile` is set.

The alert rules and the Grafana dashboard come from `cmd/dashboard`, the rules
from the expressions its panels chart. A host loads both from the flake:

```nix
services.prometheus.ruleFiles = [
  (inputs.asparges.lib.prometheusRules {
    inherit pkgs;
    job = "asparges";    # the scrape job; every rule selects it
    calendar = true;     # where calendarURL or caldavFile is set
  })
];
```

`packages.<system>.grafanaDashboards` is a directory with `asparges.json` for
Grafana's dashboard folder. Its `Node` variable picks the scrape job, `Site`
the HTTPS probe.
