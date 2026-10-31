# PodMaker

Turn YouTube videos into a private podcast feed you host yourself.

Paste a link into the web interface. PodMaker downloads the audio with
[yt-dlp](https://github.com/yt-dlp/yt-dlp), converts it to an MP3 with
[ffmpeg](https://ffmpeg.org/), and adds it to an RSS feed you can subscribe to
in Overcast, Pocket Casts, Apple Podcasts, or any app that accepts a custom feed.

- **Private by link.** The feed and audio live behind an unguessable token path.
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

Open <http://localhost:8080> and copy the feed URL from the page.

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

The first run generates a feed token and saves it to
`/data/feed-token`. The token is part of the feed URL. Treat it like a
password: anyone who has the link can listen. If you set `FEED_TOKEN`
yourself, that value is used instead.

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
| `FEED_TOKEN` | generated | Secret path segment for the feed and media. 8–128 letters, digits, `-`, or `_`. |
| `PODCAST_TITLE` | `PodMaker` | Feed title. |
| `PODCAST_DESCRIPTION` | `A private podcast, collected from YouTube.` | Feed description. |
| `PODCAST_AUTHOR` | `PodMaker` | Feed and episode author fallback. |
| `PODCAST_EMAIL` | _(empty)_ | Owner email; omit if you do not want one published. |
| `PODCAST_LANGUAGE` | `en-us` | RSS language code. |
| `PODCAST_CATEGORY` | `Technology` | Apple Podcasts category. |
| `YTDLP_PATH` | `yt-dlp` | Path to the yt-dlp binary. |

## Using the feed

1. Copy the feed URL from the feed card.
2. In your podcast app, choose **Add by URL** / **Add a private feed** and paste it.
3. New episodes appear in the feed as soon as a download finishes. Refresh the
   app if it does not pick them up immediately.

Most podcast apps require an HTTPS feed. Put PodMaker behind Caddy, nginx, or
another reverse proxy with a certificate.

## How it works

- `POST /api/episodes` validates the URL, normalizes YouTube share links, and
  queues the episode. Duplicate videos are rejected.
- A single background worker asks yt-dlp for metadata, then downloads the best
  audio and converts it to MP3 (VBR quality 5) with embedded title, artist, and
  cover art. Jobs run one at a time so encoding does not hog the machine.
- The RSS feed is generated on demand and includes only finished episodes,
  newest first. Audio is served with range support, so seeking and streaming
  work normally.
- The UI is embedded in the binary; there is no Node build step.

Data layout:

```text
data/
├── episodes.json
├── feed-token
├── images/<episode-id>.jpg
├── media/<episode-id>.mp3
└── tmp/                    # per-job scratch space
```

Back up the whole directory. Removing an episode in the UI deletes its metadata,
audio, and artwork. To rotate the feed token, stop the app, delete
`data/feed-token`, and restart with `FEED_TOKEN` unset. Existing subscriptions
will break until you add the new URL.

## Security notes

The feed token makes the URL hard to guess; it is not login. The web interface
and API are unauthenticated, and the feed URL is visible in the UI. For an
internet-facing deployment, keep the admin UI behind proxy authentication or a
private network (Tailscale, VPN, LAN). Leave `/feed/`, `/media/`, and `/images/`
reachable so podcast apps can fetch the feed and audio.

Only single-video URLs are accepted for YouTube; playlists, channels, and URLs
with embedded credentials are rejected. yt-dlp and ffmpeg run as child processes
without a shell. The container runs as a non-root user.

Downloading content may violate YouTube's terms or copyright law. Use PodMaker
for content you have the right to download.

## Development

```sh
go test ./...
go vet ./...
CGO_ENABLED=0 go build -o /tmp/podmaker ./cmd/podmaker
```

Tests cover the episode store, URL normalization and the download pipeline
(using a fake yt-dlp), feed generation, and the HTTP API. The download pipeline
was also verified against a real yt-dlp download of a short YouTube video.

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
