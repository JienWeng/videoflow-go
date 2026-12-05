# 12. Reference

[Handbook](README.md) · Previous: [Troubleshooting](11-troubleshooting.md)

## Vocabulary

| Term | Meaning |
|---|---|
| Provider | External service hosting a model |
| Connection | Saved LLM protocol, URL, credential source, and model defaults |
| Agent | A specific planning or review role with a schema-validated response |
| Engine | Image/video/vision model configuration exposed in Settings |
| Character bible | Stored appearance, personality, visual rules, and voice rules |
| Asset | Uploaded or generated file with metadata |
| Storyboard / 分镜图 | Contact sheet showing planned scene beats |
| RenderSpec | Structured request passed from application logic to a video adapter |
| Operation | Background planning/image/caption task tracked through `/ops` |
| Render job | Provider generation attempt, polled by the worker |
| Output | Downloaded video and associated thumbnail, QA, and caption data |

## Configuration map

| Variable | Role |
|---|---|
| `PORT` | HTTP bind port (default `8000`) |
| `DATABASE_PATH`, `STORAGE_ROOT` | Local SQLite database and media storage directory (`db.sqlite`, `storage`) |
| `VIDEOFLOW_CODEX_BIN`, `VIDEOFLOW_CLAUDE_BIN`, `VIDEOFLOW_AGY_BIN` | Optional overrides for Codex / Claude Code / Gemini (AGY) executables |
| `VIDEOFLOW_DISABLE_CODEX_IMAGES` | Set `1` to disable native Codex `image_gen` and use the configured image API |
| `FAL_KEY`, `GEMINI_API_KEY`, `BYTEPLUS_API_KEY`, `ARGOLINK_API_KEY` | Video / image / Gemini speech & listening API credentials |
| `OPENAI_API_KEY`, `OPENAI_BASE_URL`, `OPENAI_IMAGE_MODEL` | OpenAI Images & Whisper audio listening credentials/overrides |
| `FISH_API_KEY`, `ELEVENLABS_API_KEY` | Optional TTS voice provider credentials |
| `OPENROUTER_API_KEY`, `OPENROUTER_TEXT_MODEL`, `OPENROUTER_IMAGE_MODEL`, `OPENROUTER_VIDEO_MODEL` | OpenRouter credential and default models |
| `VIDEOFLOW_HYPERFRAMES_BIN`, `HYPERFRAMES_BROWSER_PATH`, `VIDEOFLOW_EARSHOT_BIN` | Optional composition / Chromium / earshot binary overrides |
| `VITE_API_BASE` | Frontend API base override; configured for the frontend process/build |

Configuration is read from environment variables (`compose.yml` passes common provider keys through). Saved database settings override environment defaults.

## Navigation and API

| Screen | Route | Main API areas |
|---|---|---|
| Studio (story, scenes, editor) | `/` (`/?view=story`, `/?view=edit`, `/?view=overview`) | `/graph`, `/chat`, `/a2ui`, `/scenes`, `/compositions` |
| My videos | `/render` | `/render-jobs`, `/outputs` |
| Library (characters, assets) | `/library` | `/characters`, `/assets`, `/style` |
| Voices | `/voices` | `/voice/state`, `/voice/profiles`, `/voice/samples` |
| Projects | `/projects` | `/projects` |
| Costs | `/costs` | `/costs` |
| Settings | `/settings` | `/settings/providers`, `/settings/app` |

Use the running Go backend for request schemas. Posting generation endpoints can incur provider usage. Health and model listing are not substitutes for an end-to-end generation check.

### Chat over A2UI (`POST /a2ui`)

The chat panel talks to the assistant over [A2UI](https://a2ui.org) (protocol v1.0), Google's open protocol for agent-written interfaces. `POST /a2ui` takes the `POST /chat` body (`message`, `selected`, `attachments`, `auto`, `full`, `answer`, `creation_brief`, `history`) and answers with a server-sent event stream (`text/event-stream`), one A2UI message (`{"version":"1.0", …}`) per `data:` line. It runs the same chat turn as `POST /chat` (`runChatTurn` in `internal/api/chat.go`), sits behind the same login and has no 5-minute request limit, like `/events`.

Each turn is one surface (`createSurface`, catalog `https://videoflow.app/a2ui/catalog/v1`: the A2UI basic catalog plus `VideoFlowAction`). Its data model, set with `updateDataModel`:

| Path | What |
|---|---|
| `/steps` | the phases, `[{name, label, status}]`: `read_project`, `ask_ai_session`, `check_answer` |
| `/reply` | the reply, growing about 48 bytes per update. The AI session answers with one JSON object and the server may rewrite its reply, so it is sent after the turn, not token by token |
| `/state` | the shared state `{stages, decisions, mode}`: `GET /stages`, the decision log of `GET /decisions`, and `manual`/`auto`/`full`. A part that changes is updated at `/state/stages` or `/state/decisions` |
| `/intent` | the prepared card (intent, including `decision`), when there is one |
| `/result` | what became of the card: set at once for `clear_failed_videos`, otherwise after the card ran |
| `/run` | `{status: "running"}`, then `{status: "finished", result}` (`result` is exactly the `POST /chat` response plus `a2ui_surface`) or `{status: "error", message, code}` (`code` is `chat_context_invalid` or `http_<status /chat would answer>`) |

`updateComponents` adds a `body` column holding the assistant's own interface (`ui-root`) and the card (`card`, a `VideoFlowAction` bound to `/intent` and `/result`). The app draws `VideoFlowAction` as its own priced cards (`ActionCard`, `ScenesCard`, `VideoSwitchCard`, …).

The assistant may add an optional `ui` to its answer: basic-catalog `Text`, `Image`, `Row`, `Column`, `List`, `Card`, `Button`, `ChoicePicker` and `Divider` only, with literal values, at most 30 components (`internal/api/a2ui_catalog.go`). Every button and choice is rewritten to send the `videoflow.reply` action. Anything else drops the whole `ui`; the reply is still shown. The `ui` also reaches `POST /chat` answers, already checked.

A request may instead be an A2UI action (`{"version":"1.0","action":{name, surfaceId, sourceComponentId, timestamp, context}}`, plus the chat fields):

- `videoflow.reply` (`context.reply`): a choice picked in the assistant's interface, planned as the user's next message. It never runs a card.
- `videoflow.card_result` from `card`: the user ran the card. `context` is `{"op_id": "…"}` for a background op, or how the card ended. With an op, the request follows it on the event bus, updates `/state` when the project changes, sets `/result` (`{op_id, kind, status, error, result}`) when the op ends, then `/run`. It stops following after 30 minutes or when the page leaves. An op of another project ends with `/run` `{status: "error", code: "http_404"}`.

The panel's client is `frontend/src/lib/a2ui/` (`a2ui.mjs` folds the messages into surfaces; `A2UINode.svelte` draws them). It is on by default; set `localStorage['videoflow.chat.a2ui'] = 'off'` to use `POST /chat` only. When a request cannot start (an older backend, a refused request, no stream), the panel sends the same message to `POST /chat` instead and draws the `ui` and card the same way. A request that started and then failed is shown as an error, never sent again, so a turn is never planned twice. At most two requests follow ops at a time; a further card reports its op once it ends.

## Maintainer checks

From the repository root:

```sh
go test ./...
make build
```

From `frontend`:

```sh
npm run check
npm run build
```

### Assistant evaluation

The assistant is checked in two layers.

**Deterministic, in CI.** `go test ./internal/api` includes golden tests of what each chat turn is given and how its answer is post-processed, with a fake planner (no Codex, Claude, or AGY CLI is started, nothing is paid for):

- `internal/api/chat_eval_test.go` builds eight projects from saved state (empty; brief only; characters without pictures; characters without voices; scenes ready to render; clips made, not edited; edited, not exported; exported) and sends one turn in manual, auto and Full auto. The turn must carry the stage map of `GET /stages`, the decision log (`decided_so_far`), the mode's rules, stay under 24 KB, and hold no key.
- `internal/api/chat_decision_matrix_test.go` runs assistant mode × the planner's decision × decision log × stage × the user's words through the same function every turn ends with.

**Live and scored, by hand only.** `scripts/assistant_eval.py --suite stages` sends scenario messages to a running backend, for the stage the open project is in (cases for other stages are skipped), in manual, auto and Full auto, and scores each reply: the right step for the stage, acting or asking as it should, no question about something already decided, stated assumptions, the user's language in a short plain reply, and no per-step buttons in Full auto.

```sh
python3 scripts/assistant_eval.py --suite stages --out run.json
python3 scripts/assistant_eval.py --suite stages --out next.json --compare run.json
python3 scripts/assistant_eval.py --suite stages --dry-run   # offline check of cases and rubric
python3 -m unittest scripts/test_assistant_eval.py           # offline unit tests
```

Each case is one or two turns of the AI session selected in Settings (your Codex, Claude Code, or Gemini (AGY) sign-in), so a run uses real session usage; run it yourself, never in CI. The script only calls `/chat` (which prepares a button and runs nothing), reads `/stages`, `/decisions`, `/characters` and `/scenes`, and adds then removes the decisions a case seeds; it refuses any other request. It prints a table per case, scores per stage and per criterion, the overall score and the unnecessary-question rate, and `--compare` lists regressions against an earlier report. Run it on projects at different stages to cover them all. The default `--suite basic` runs the older everyday-request checks.
