# VideoFlow Go

VideoFlow is a local-first AI video production studio built with a Go backend and SvelteKit frontend. Text planning uses a locally signed-in Codex, Claude Code, or Gemini (AGY) CLI; media generation uses your own keys for fal.ai, Google Gemini, BytePlus ModelArk, ArgoLink, OpenRouter, OpenAI, Fish Audio, or ElevenLabs.

## Quick start (Docker)

Prerequisites: Git and Docker with Docker Compose.

```sh
git clone https://github.com/JienWeng/videoflow-go.git
cd videoflow-go
docker compose up --build -d
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080).

Sign in to Codex, Claude Code, or Gemini (AGY) inside the backend container for local text planning:

```sh
docker compose exec backend codex login --device-auth
# or
docker compose exec backend claude auth login
# or
docker compose exec backend agy acp --login
```

Configure image, video, voice, and listening providers under **Settings → AI setup** and **Settings → AI connections** (see [provider setup](docs/PROVIDERS.md)), then open **Studio** (`/`) to describe your story in Chat.

## Run from source

For contributors and local development (requires Go, Node 24, and FFmpeg/FFprobe):

```sh
make build
./bin/videoflow-server
```

In another terminal, start the frontend:

```sh
cd frontend
npm install
npm run dev -- --host 127.0.0.1
```

Open [http://localhost:5173](http://localhost:5173).

## Documentation

- [Installation & test checklist](llms.txt)
- [VideoFlow handbook](docs/handbook/README.md)
- [Provider routing & capabilities](docs/PROVIDERS.md)
- [Local director sessions, voices & editing](docs/LOCAL-DIRECTOR.md)
- [Browser workflow & recovery](docs/BROWSER-WORKFLOW.md)
- [Browser launcher quick start](docs/QUICKSTART.txt) — for native ZIP downloads
- [Release notes](docs/release-notes.md)
