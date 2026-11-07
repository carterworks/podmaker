# PodMaker

Turn YouTube videos into private podcast feeds you host yourself.

Paste a link into the web interface. PodMaker downloads the audio with
[yt-dlp](https://github.com/yt-dlp/yt-dlp), converts it to an MP3 with
[ffmpeg](https://ffmpeg.org/), and adds it to the feed you choose. Subscribe to
each feed in Overcast, Pocket Casts, Apple Podcasts, or any app that accepts a
custom feed.

- **Multiple private feeds.** Each feed has its own URL, title, description,
  artwork, and episode list. Start with one, add more whenever you want.
- **Ready-made artwork.** Every feed gets a bundled 1400 × 1400 default cover,
  and you can replace it with your own upload at any time.
- **Private by link.** Feeds and audio live behind unguessable token paths.
- **Transcripts and chapters.** When a video has captions or chapters, new
  episodes get a WebVTT transcript and Podcasting 2.0 JSON chapters in their
  feed.
- **Small footprint.** One Go binary, embedded UI, no database, one download at a time.
- **Easy to run.** A multi-stage Docker image with yt-dlp and ffmpeg included.
- **Easy to build.** GitHub Actions tests the code and publishes an image to GHCR.

## Quick start

```sh
docker run -d \
  --name podmaker \
  --restart unless-stopped \
  -p 8080:8080 \
  -v podmaker-data:/data \
  -e PUBLIC_BASE_URL="http://localhost:8080" \
  -e PODCAST_TITLE="My Private Podcast" \
  ghcr.io/carterworks/podmaker:latest
```

Open <http://localhost:8080>. You start with a single feed; use **New feed** in
the feed bar to add another, and the pencil button to edit its title,
description, or artwork.

The named volume keeps data across container replacements. To use a host
directory instead, the container needs write access as UID/GID 10001:

```sh
mkdir -p podmaker-data
sudo chown -R 10001:10001 podmaker-data
docker run ... -v "$PWD/podmaker-data:/data" ...
```

`PUBLIC_BASE_URL` is the address podcast clients will use. Set it to your
public HTTPS URL when deploying behind a reverse proxy. If you leave it unset,
PodMaker derives links from each request's `Host` header and
`X-Forwarded-Proto`.

The first run creates a default feed using the `PODCAST_*` values below. Its
secret token is saved in `feeds.json` (and seeded from `/data/feed-token` for
compatibility with older installs). Each feed has its own token in its URL, so
treat every feed URL like a password: anyone who has it can listen. New feeds
get their own generated tokens.

Once `feeds.json` exists, feed titles, descriptions, and artwork are managed in
the web UI. The environment variables only seed the initial feed; the author,
email, language, and category values are also defaults for feeds you create
later.

### Docker Compose

Edit [`compose.yaml`](compose.yaml) — at least `PUBLIC_BASE_URL` and the image
name if you forked the repository — then:

```sh
docker compose up -d
```

### From source

Requires Go 1.26+, `yt-dlp`, and `ffmpeg` with `ffprobe` on your `PATH`.

```sh
go run ./cmd/podmaker
```

The app listens on `:8080` and stores data in `./data` by default. If your
machine has no C compiler, use `CGO_ENABLED=0 go run ./cmd/podmaker`; the app
is pure Go.

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `PORT` | `8080` | HTTP port. |
| `DATA_DIR` | `./data` (`/data` in the image) | Episodes, token, media, and images. |
| `PUBLIC_BASE_URL` | _(derived from request)_ | Absolute URL used for feed and enclosure links, e.g. `https://pod.example.com`. |
| `FEED_TOKEN` | generated | Token for the initial/default feed. New feeds always get generated tokens. |
| `PODCAST_TITLE` | `PodMaker` | Title for the initial feed; editable in the UI afterward. |
| `PODCAST_DESCRIPTION` | `A private podcast, collected from YouTube.` | Description for the initial feed; editable in the UI afterward. |
| `PODCAST_AUTHOR` | `PodMaker` | Author for the initial and new feeds. |
| `PODCAST_EMAIL` | _(empty)_ | Owner email; omit if you do not want one published. |
| `PODCAST_LANGUAGE` | `en-us` | RSS language code for the initial and new feeds. |
| `PODCAST_CATEGORY` | `Technology` | Apple Podcasts category for the initial and new feeds. |
| `YTDLP_PATH` | `yt-dlp` | Path to the yt-dlp binary. |

### Health checks

`GET /healthz` is the plain liveness check used by the container. `GET /health`
returns JSON with the build version and commit, feed and episode counts, the
number of ready episodes, and the latest ready episode's publication date:

```json
{
  "status": "ok",
  "version": "8f629b6",
  "commit": "8f629b6...",
  "buildDate": "2026-11-07T20:28:04Z",
  "feeds": 1,
  "episodes": 6,
  "readyEpisodes": 6,
  "latestEpisode": "2026-11-07T00:59:02Z"
}
```

The version is injected at build time from the git commit or release tag.

## Using feeds

1. Pick a feed in the feed bar, or choose **New feed** and give it a title,
   description, and artwork.
2. Copy that feed's URL from the feed card.
3. In your podcast app, choose **Add by URL** / **Add a private feed** and paste it.
4. Add YouTube links with that feed selected. New episodes appear in its feed as
   soon as a download finishes.

Each feed is independent: switching feeds changes the feed card, the add-video
target, and the episode library below. Most podcast apps require an HTTPS feed.
Put PodMaker behind Caddy, nginx, or another reverse proxy with a certificate.

### Sharing from an iOS share sheet

PodMaker accepts two optional query parameters:

- `url` — the video URL to stage in the add form.
- `feed` — the title (or id) of the feed to select. Matching is
  case-insensitive; if nothing matches, PodMaker keeps your current feed and
  says so.

Both parameters only prefill the page. Nothing is added until you tap **Add
episode**, so a shared link can't queue downloads by itself. After staging,
PodMaker removes the parameters from the address bar.

The iOS share sheet can't target a web page directly, so use a Shortcut:

1. In Shortcuts, create a shortcut and turn on **Show in Share Sheet** for URLs.
2. Add **URL Encode** with **Shortcut Input**.
3. Add **Text** with
   `https://podmaker.example.com/?feed=Morning%20Brief&url=` followed by the
   encoded text, then add **Open URLs** with that text.

Running the shortcut from YouTube's share sheet opens PodMaker with the video
ready; tap **Add episode**.

## How it works

- Each feed has a title, description, optional artwork, and a unique random URL
  token. The default feed is created on first run; new feeds are created from the
  web UI.
- `POST /api/episodes` validates the URL, normalizes YouTube share links, and
  queues the episode for a specific feed. The same video may be added to more
  than one feed, but duplicates within a feed are rejected.
- A single background worker asks yt-dlp for metadata, then downloads the best
  audio and converts it to MP3 (VBR quality 5) with embedded title, artist, and
  cover art. Jobs run one at a time so encoding does not hog the machine.
- After the audio download, a second yt-dlp pass fetches manual captions first,
  then auto-generated captions, preferring English. YouTube's rolling caption
  VTT is rewritten into clean WebVTT (one line per cue, no word-timing tags or
  positioning metadata) so Apple Podcasts can ingest it. Chapters come from
  yt-dlp metadata when available; otherwise PodMaker reads timestamped chapter
  lines from the video description. A late first chapter gets an `Intro` entry
  at `00:00:00`. Missing captions or chapters never fail the episode.
- Each RSS feed is generated on demand from that feed's finished episodes,
  newest first. Audio is served with range support, so seeking and streaming
  work normally. Transcripts and chapter files reuse the same token-scoped
  `/media/` path, so they inherit the existing media proxy rules.
- The UI is embedded in the binary; there is no Node build step.

### Transcripts and chapters

New downloads only. Existing episodes are not backfilled.

PodMaker advertises transcripts with `<podcast:transcript>` (`text/vtt`, with a
language attribute and `rel="captions"`) and chapters with `<podcast:chapters>`
(`application/json+chapters`, format version 1.2.0). Chapter titles and
timestamps are also copied into the episode show notes, because Apple Podcasts
reads description-based chapters as well as the RSS file. Apple Podcasts has
supported Podcasting 2.0 JSON chapter files since iOS/iPadOS 26.2; older Apple
Podcasts versions may not show them, and other apps may show only titles or
ignore the files entirely.

Apple does not automatically generate transcripts or chapters for private feeds
added by URL; only catalog-distributed episodes get that treatment. Provided
transcript and chapter files can still be used by Apple Podcasts, but the
private-feed limitation is outside PodMaker's control. Podcasting 2.0 clients
can always use the linked files.

If a video has no captions, no transcript tag is added. If it has no yt-dlp
chapters and no recognizable timestamp list in the description, no chapters
file is added. Either way, the audio episode still succeeds. Deleting an episode
removes its transcript and chapter files along with its audio and artwork.

Transcripts written by older versions are rewritten into the clean WebVTT
format on startup, so existing episodes do not need to be re-downloaded.
Transcript and chapter URLs carry an `?v=` value derived from the file's
modification time so podcast apps fetch the new copy; audio enclosure URLs stay
stable.

Data layout:

```text
data/
├── feeds.json                 # feed titles, descriptions, URLs, artwork
├── episodes.json              # episode metadata and feed assignments
├── feed-token                 # seed token for the original default feed
├── images/
│   ├── <episode-id>.jpg       # episode cover from YouTube
│   └── feed-<feed-id>-<id>.jpg|png
├── media/
│   ├── <episode-id>.mp3
│   ├── <episode-id>.vtt       # transcript, when available
│   └── <episode-id>.json      # Podcasting 2.0 chapters, when available
└── tmp/                       # per-job scratch space
```

Back up the whole directory. Removing an episode in the UI deletes its metadata,
audio, and artwork. Feed tokens are stored in `feeds.json`; changing a token
there (and restarting) gives you a new private URL, but existing subscriptions
will break until you add the new one.

## Security notes

The feed tokens make the URLs hard to guess; they are not login. The web
interface and API are unauthenticated, and each feed URL is visible in the UI.
For an internet-facing deployment, keep the admin UI behind proxy
authentication or a private network (Tailscale, VPN, LAN). Leave `/feed/`,
`/media/`, and `/images/` reachable so podcast apps can fetch feeds, audio,
transcripts, and chapters. Treat every feed URL like a password: do not submit
it to public directories or hosted validators, because those services receive
the token.

Only single-video URLs are accepted for YouTube; playlists, channels, and URLs
with embedded credentials are rejected. Artwork uploads are limited to JPEG/PNG
files up to 5 MB. yt-dlp and ffmpeg run as child processes without a shell. The
container runs as a non-root user.

Downloading content may violate YouTube's terms or copyright law. Use PodMaker
for content you have the right to download.

## Development

```sh
go test ./...
go vet ./...
CGO_ENABLED=0 go build -o /tmp/podmaker ./cmd/podmaker
```

Tests cover the multi-feed store and migration, feed generation, artwork
uploads, URL normalization, transcript/chapter extraction and conversion, the
download pipeline (using a fake yt-dlp), token-scoped media serving, and the
HTTP API. The audio download path was previously verified against a real yt-dlp
download of a short YouTube video, including inside the Docker image; transcript
and chapter handling is covered with fake yt-dlp fixtures.

Build the container locally with:

```sh
docker build -t podmaker .
docker run --rm -p 8080:8080 -v podmaker-dev:/data podmaker
```

The image downloads the latest yt-dlp release at build time. yt-dlp changes
often; rebuild or pull a fresh image if downloads start failing.

## Deployment / CI

[`.github/workflows/docker.yml`](.github/workflows/docker.yml) runs tests, then
builds the image and pushes it to `ghcr.io/<owner>/<repo>` on pushes to `main`
and on `v*` tags. Pull requests build the image without pushing. A weekly
scheduled build picks up new yt-dlp releases.

The workflow builds for the runner's architecture (linux/amd64). To publish
arm64 images too, add `platforms: linux/amd64,linux/arm64` to the
`docker/build-push-action` step and enable QEMU. The Dockerfile already selects
the right yt-dlp build per architecture.

GHCR packages are private by default. Either make the package public in the
repository's package settings or run `docker login ghcr.io` on the host before
pulling.

## License

MIT
