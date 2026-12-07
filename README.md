<p align="center"><img src="docs/banner.svg" alt="VideoFlow: take a story idea through script, scenes, shots and clips to a finished video" width="100%"></p>

<p align="center">
  <img alt="Go 1.26" src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white">
  <img alt="Svelte 5" src="https://img.shields.io/badge/Svelte-5-FF3E00?style=flat-square&logo=svelte&logoColor=white">
  <img alt="SvelteKit 2" src="https://img.shields.io/badge/SvelteKit-2-FF3E00?style=flat-square&logo=svelte&logoColor=white">
  <img alt="Docker Compose" src="https://img.shields.io/badge/Docker-Compose-2496ED?style=flat-square&logo=docker&logoColor=white">
  <a href="https://github.com/JienWeng/videoflow-go/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/JienWeng/videoflow-go/ci.yml?branch=main&style=flat-square&label=CI"></a>
  <img alt="Last commit" src="https://img.shields.io/github/last-commit/JienWeng/videoflow-go?style=flat-square">
</p>

## Overview

VideoFlow is a local-first AI video production studio built with a Go backend and a SvelteKit frontend. You describe a story; VideoFlow helps you turn it into a script, scenes, shots, character and storyboard pictures, rendered clips and a finished, captioned video, with review points before paid image and video work.

Text planning uses a locally signed-in Codex, Claude Code or Gemini (AGY) CLI. Media generation uses your own keys for fal.ai, Google Gemini, BytePlus ModelArk, ArgoLink, OpenRouter, OpenAI, Fish Audio or ElevenLabs. Your database and media files stay on your computer; prompts and selected references go only to the providers you configure.

## Highlights

- **Story canvas.** The whole project as a living map of scenes, shots, characters, assets and renders. Click any node to work on it.
- **Guided chat or hands-on.** Chat with the story assistant, run **Create story / Full auto**, or edit scenes, characters and assets directly in Advanced views.
- **Reusable characters and style.** Character descriptions and approved reference images are reused when making scene pictures and clips.
- **Voice first.** Speech can be made before video, so clips lip-sync to the saved character voice, and captions follow what is actually heard.
- **Editor and AI editor.** A timeline for video, audio and captions, plus a separate AI editing session that proposes changes you accept or discard.
- **Costs and recovery.** A costs view of what each paid service was asked to make, and saved intermediate work so you can retry one step instead of the whole story.

## Screenshots

| | |
|---|---|
| <img src="docs/screenshots/canvas.png" alt="Story canvas with scenes, shots and characters"><br><sub>Story canvas: scenes, shots and cast</sub> | <img src="docs/screenshots/story.png" alt="Scene view with references and spoken script"><br><sub>Scene view: references, look and spoken script</sub> |
| <img src="docs/screenshots/edit.png" alt="Video editor with video, audio and caption tracks"><br><sub>Editor: video, audio and caption tracks</sub> | <img src="docs/screenshots/settings.png" alt="AI setup settings"><br><sub>AI setup: which service does each job</sub> |
| <img src="docs/screenshots/library.png" alt="Library of characters, backgrounds and media"><br><sub>Library: characters, backgrounds and media</sub> | <img src="docs/screenshots/welcome.png" alt="Welcome dialog"><br><sub>First run</sub> |

<sub>Captured from a fresh local build with a small hand-typed sample story and no providers connected.</sub>

## How it works

```mermaid
flowchart TB
    subgraph UI["Browser: SvelteKit + Svelte 5"]
      CV[Story canvas]
      CH[Chat over A2UI]
      ED[Editor]
    end

    subgraph Server["Go server (cmd/server)"]
      API["HTTP API<br/>internal/api"]
      EV["Event stream<br/>internal/events"]
      JOBS["Render workers<br/>internal/jobs"]
      DIR["Local director<br/>internal/director"]
      COMP["Composition<br/>internal/composition"]
      DB[("SQLite<br/>internal/db")]
    end

    CLI["Codex / Claude Code / Gemini (AGY)<br/>local CLI session"]
    PROV["Media providers<br/>fal.ai, Gemini, BytePlus, ArgoLink,<br/>OpenRouter, OpenAI, Fish Audio, ElevenLabs"]
    FF["FFmpeg / FFprobe<br/>HyperFrames"]

    UI <-->|"REST + SSE"| API
    EV -.-> UI
    API --> DB
    API --> DIR --> CLI
    API --> JOBS --> PROV
    JOBS --> DB
    API --> COMP --> FF
```

The story moves through these stages (from the [handbook](docs/handbook/01-how-it-works.md)):

```mermaid
flowchart LR
  Idea --> Script --> Scenes --> Shots --> Storyboard --> Job --> Output
  Characters --> Scenes
  Assets --> Shots
  Style --> Storyboard
  Output --> QA
  Output --> Captions
```

A **project** holds a story, its reusable people and objects, and its output history. A **script** is divided into **scenes**, each with ordered **shots**. A **render job** asks a provider for video, and an **output** is the downloaded take. The local CLI session does the writing and planning; application services carry out only approved work.

## Tech stack

| Layer | Technology |
|---|---|
| Backend | Go 1.26, chi router, modernc SQLite (pure Go, WAL mode) |
| Frontend | Svelte 5, SvelteKit 2 (static adapter), Vite, Tailwind CSS 4, shadcn-svelte, Svelte Flow |
| Planning | Local Codex, Claude Code or Gemini (AGY) CLI sessions |
| Media | FFmpeg and FFprobe, HyperFrames 0.9.33 for composition, earshot for sound |
| Providers | fal.ai, Google Gemini, BytePlus ModelArk, ArgoLink, OpenRouter, OpenAI, Fish Audio, ElevenLabs |
| Packaging | Docker Compose (backend and nginx frontend), browser-launcher ZIPs for macOS and Linux |
| CI | GitHub Actions: gofmt, go vet, `go test -race`, svelte-check, Node tests, frontend build |

## Quick start (Docker)

Prerequisites: Git and Docker with Docker Compose.

```sh
git clone https://github.com/JienWeng/videoflow-go.git
cd videoflow-go
docker compose up --build -d
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080).

Sign in to Codex, Claude Code or Gemini (AGY) inside the backend container for local text planning:

```sh
docker compose exec backend codex login --device-auth
# or
docker compose exec backend claude auth login
# or
docker compose exec backend agy acp --login
```

Configure image, video, voice and listening providers under **Settings → AI setup** and **Settings → AI connections** (see [provider setup](docs/PROVIDERS.md)), then open **Studio** (`/`) to describe your story in Chat.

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

Checks, as run in CI:

```sh
make test                       # go test -v ./...
cd frontend && npm run check && npm test
```

Pre-built preview packages (pre-releases) are on the [Releases](https://github.com/JienWeng/videoflow-go/releases) page.

## Documentation

- [Installation & test checklist](llms.txt)
- [VideoFlow handbook](docs/handbook/README.md)
- [Provider routing & capabilities](docs/PROVIDERS.md)
- [Local director sessions, voices & editing](docs/LOCAL-DIRECTOR.md)
- [Browser workflow & recovery](docs/BROWSER-WORKFLOW.md)
- [Browser launcher quick start](docs/QUICKSTART.txt), for native ZIP downloads
- [Release notes](docs/release-notes.md)

## Project structure

```text
videoflow-go/
├── cmd/server/          # Entry point: API server, optional bundled interface
├── internal/
│   ├── api/             # HTTP routes, chat, autopilot, A2UI
│   ├── agents/          # Prompts and skills for the story assistant
│   ├── director/        # Runs local Codex / Claude Code / AGY sessions as planners
│   ├── providers/       # Image, video, speech and listening provider adapters
│   ├── jobs/            # Render workers and polling
│   ├── composition/     # Editing interchange, HyperFrames, subtitles, soundtrack
│   ├── media/           # FFmpeg and FFprobe helpers
│   ├── speech/          # Spoken-line timing
│   ├── seedance/        # Seedance clip prompts
│   ├── costs/           # Paid-request cost tracking
│   ├── db/, models/     # SQLite schema, migrations and data access
│   └── config/, routing/, events/, presets/, desktop/
├── frontend/            # SvelteKit app (canvas, chat, editor, settings)
├── deploy/              # Dockerfiles and nginx config
├── docs/                # Handbook and guides
├── scripts/             # Packaging, media build and assistant evals
├── compose.yml
└── Makefile
```

## Licence

There is no licence file at the repository root yet, so all rights are reserved by default. Third-party notices for the frontend are in [frontend/THIRD_PARTY_NOTICES.md](frontend/THIRD_PARTY_NOTICES.md).
