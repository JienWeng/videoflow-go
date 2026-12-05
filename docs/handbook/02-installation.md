# 2. Install from zero

[Handbook](README.md) · Previous: [How it works](01-how-it-works.md) · Next: [Projects](04-projects.md)

VideoFlow runs via Docker Compose (recommended) or directly from source. Pick one below.

## Choose how to run it

| You want to | Use |
|---|---|
| Run the full stack with minimal setup | Docker (below) |
| Develop or modify Go / Svelte code | Run from source (below) |

VideoFlow is a Go backend and a SvelteKit frontend. It uses FFmpeg (with FFprobe), Chromium, HyperFrames, and Codex / Claude Code / Gemini (AGY) CLIs, all pre-installed in the Docker image. Text planning uses a locally signed-in Codex, Claude Code, or Gemini (AGY) session; video, image, voice, and listening services are connected in **Settings → AI connections** and **Settings → AI setup**. See [Provider routing](../PROVIDERS.md).

## 1. Docker

```sh
git clone https://github.com/JienWeng/videoflow-go.git
cd videoflow-go
docker compose build
docker compose up -d --no-build
```

Open [http://localhost:8080](http://localhost:8080). Your projects and files live in the `videoflow-data` volume, and agent sign-ins in `videoflow-agent-auth`, so they survive restarts and rebuilds. Optional keys can be set as environment variables in `compose.yml` (for example `FISH_API_KEY`, `ELEVENLABS_API_KEY`), or entered later in Settings.

## 2. Run from source

You need Go (the version in `go.mod`), Node 24, and FFmpeg with FFprobe on your `PATH`.

```sh
git clone https://github.com/JienWeng/videoflow-go.git
cd videoflow-go
make build
./bin/videoflow-server          # the API, on port 8000 unless PORT is set
```

In a second terminal:

```sh
cd frontend
npm ci
npm run dev -- --host 127.0.0.1
```

Open [http://localhost:5173](http://localhost:5173).

## Captions and fonts

Caption word timing uses the configured **Listening to audio** service (OpenAI `whisper-1` or Google Gemini `gemini-3.5-transcribe`). FFmpeg must include the `ass` filter (check with `ffmpeg -filters`). HyperFrames embeds its bundled `Inter` caption font, and Chinese/CJK captions can use bundled `NotoSansCJK` in Docker or fonts placed in `storage/fonts/`.

## Stop and restart

Wait for operations to finish. Docker: `docker compose stop`, then `docker compose up -d --no-build` to start again. From source: press Ctrl+C in each terminal. Back up the database and storage together before upgrades; see [Projects](04-projects.md). For startup errors, use [Troubleshooting](11-troubleshooting.md).
