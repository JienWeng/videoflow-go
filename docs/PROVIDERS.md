# Provider routing

This guide describes the provider architecture on current source.

| Task | Fresh-install default | Other supported providers |
| --- | --- | --- |
| Story, chat, shot/prompt writing, self-check QA, AI edit | Selected local Claude Code / Codex session | Switch session / engine in Studio |
| Vision / style-reference analysis | Active local AI session (`Codex`, `Claude Code`, or `Gemini (AGY)`) | Built into the active Studio session |
| Audio listening (caption word timing) | OpenAI (`whisper-1`) or Google Gemini (`gemini-3.5-transcribe`) | Whichever configured key is present |
| Characters, props, locations, storyboards | Codex built-in `image_gen` when a Codex session is active | OpenAI Images, Google Gemini (Nano Banana), fal.ai, OpenRouter |
| Scene/shot video | fal.ai (`bytedance/seedance-2.0/fast/...`) | BytePlus ModelArk, Google Gemini Omni Flash, ArgoLink (`seedance-2.0` / `2.5`), OpenRouter |
| Voice synthesis (TTS & voice-first) | Saved character voice (Fish Audio / ElevenLabs / Gemini TTS) | Choose per character in `/voices` or Settings |

## Set up and switch

Open **Settings → AI connections** to save provider API keys (`FAL_KEY`, `GEMINI_API_KEY`, `OPENAI_API_KEY`, `BYTEPLUS_API_KEY`, `ARGOLINK_API_KEY`, `OPENROUTER_API_KEY`, `FISH_API_KEY`, `ELEVENLABS_API_KEY` via `compose.yml` or environment variables), and **Settings → AI setup** to choose default image, video, voice, and listening providers and models. Set up a local text engine in [Local sessions](LOCAL-DIRECTOR.md). Keys are sent only by the local backend; presence of a key is not proof of account access.

Switching providers restores its previous model choices. Image/reference model IDs cannot be sent to a video-only provider, and a model ID from one provider is rejected under another. All text planning/writing uses the selected native session.

Media **Check configuration** verifies the locally saved configuration, not the account's permissions or a paid generation. Media **Verify** checks the supported model profile without submitting generation. OpenRouter's text-model verification is a small billable completion. A later small, budgeted generation is needed to verify real account/model access and output quality.

## Codex-first images

A capable selected Codex session uses the CLI's built-in image_gen tool first. Character sheets, props, locations and storyboards share this route. It uses the signed-in native account, not an image API key passed by VideoFlow. The planning turn keeps image generation disabled; a separate restricted image turn receives the current reference images and returns a file for validation/import. Generated assets still require reference approval.

The image API is a fallback only when the backend detects missing native capability or unsupported input before starting the image turn, such as more than five reference images. Once a native turn starts, errors and assistant-reported unsupported results pause for review and never automatically trigger another paid image request. Claude Code sessions use the configured image API. Video still uses the selected video provider.

Create story shows this route and fallback policy. Saved asset metadata identifies the provider actually used. CLI capability detection is not proof of account-level image access: a real native generation is needed to verify that. A session marked review_required must be reviewed by the user before any new native work.

## Initial supported profiles

| Provider | Default model | Behavior |
| --- | --- | --- |
| fal.ai images | `fal-ai/nano-banana-2` | Text-only requests use this endpoint. Reference-conditioned requests use its documented `/edit` sibling with `image_urls`; at most 14 references. Explicit `/edit` selection requires references. |
| fal.ai video | `bytedance/seedance-2.0/fast/image-to-video` | Uses the approved scene keyframe as `image_url`; optional last frame maps to `end_image_url`. 4–15 seconds, 480p/720p. |
| fal.ai video alternative | `bytedance/seedance-2.0/fast/text-to-video` | For renders without a keyframe; reference frames are not silently discarded. |
| BytePlus video | `dreamina-seedance-2-0-260128` | Direct international ModelArk task API, with typed text/image content and explicit frame roles. This profile exposes 4–15 seconds and 480p/720p. |
| OpenRouter | Existing configured models | Discovered/validated through the existing modality-specific catalogs. |

These are explicit supported profiles, not a promise that every arbitrary fal or BytePlus model ID accepts the same input schema. Adding another model requires its documented payload/capabilities and adapter tests. Account availability remains provider-controlled. No prices or cheapest-model claim are inferred from these defaults.

The official endpoints are `https://queue.fal.run`, `https://ark.ap-southeast.bytepluses.com/api/v3`, and `https://openrouter.ai/api/v1`. BytePlus here is the international service, not mainland Volcengine Ark. Do not reuse Volcengine model IDs/endpoints under this connection.

## Saved work and paid-job safety

Fresh unselected media routes default to fal. Existing explicit OpenRouter routes remain OpenRouter. Legacy saved image/video model overrides are given an explicit OpenRouter route during migration. Existing jobs retain their original provider, model, endpoint and upstream ID.

Guided creation captures its media routes before beginning paid stages. Later Settings changes affect new requests, not that pipeline or a submitted video job. Provider request IDs are stored before polling. Re-render is an explicit new paid request on the original route. Unknown video submission results stay fenced for reconciliation; video jobs never automatically submit to another provider as a fallback.

My videos shows the saved job/provider and can resume a verified existing provider ID. This resumes polling only. fal's queue status `COMPLETED` is followed by result retrieval; the result can still report failure. BytePlus task states map to the app's pending/running/completed/failed states. Saved outputs continue through the existing editor, caption burn, assembly and download paths.

Provider keys are not attached to output downloads, and production output URLs cannot reach local/private services. Selected local references are encoded for the generation request; localhost storage URLs are not sent as if they were publicly reachable.

## Verification

Local tests use separate counting provider mocks, real FFmpeg and browser checks. They verify auth/payload translation, defaults and migration, provider/model switching, reference conditioning, pipeline/worker route snapshots, failure/recovery behavior and downloadable outputs. No paid generation is used by these tests.

Official references: [fal queue API](https://fal.ai/docs/documentation/model-apis/inference/queue), [fal Seedance image-to-video schema](https://fal.ai/models/bytedance/seedance-2.0/fast/image-to-video/api), [fal image-edit schema](https://fal.ai/models/fal-ai/nano-banana-2/edit/api), [BytePlus creation API](https://docs.byteplus.com/en/docs/modelark/create-video-generation-task-api), [BytePlus retrieval API](https://docs.byteplus.com/en/docs/modelark/get-video-generation-task-api).

Known advanced-API limitation: omit `seed` for the current BytePlus Seedance 2.0 profile. The adapter currently forwards an explicitly supplied seed even though that model does not document it; the guided UI never supplies seed. fal's overview and detailed schema differ on seed support, so no live seed guarantee is made.

## Current connected video/audio flow

See [Connected video workflow](CONNECTED-VIDEO-WORKFLOW.md). On supported models, scene render plans default to native audio. A story made in several clips asks its clips for dialogue and ambience only and gets one music bed in the edit (see "Sound across clips" below); a single clip may make its own music; saved-voice and silent modes remain explicit. Saved voices are only prerequisites for saved-voice mode. The worker preserves the selected mode and the local unit/plan metadata, and strips local metadata before contacting providers. Automatic grouping minimizes calls and generated seconds, and matching planned clips are reused. The composition editor preserves clip audio and applies uploaded/library music gain/fades to both preview and local export. Existing silent videos do not acquire native sound by changing a setting.

### Direct OpenAI image fallback

Save a key under **Settings → AI connections → OpenAI Images**, or provide
`OPENAI_API_KEY` to the backend. The configured OpenAI route takes precedence
over the regular image provider when native Codex images are unavailable or the
inputs are known to be incompatible. It handles both prompt-only generations
and reference-conditioned edits, including character sheets and storyboards.

The backend uses `https://api.openai.com/v1` and `gpt-image-2` by default.
An operator can set `OPENAI_BASE_URL` to a trusted HTTPS base URL including its
API version path, and `OPENAI_IMAGE_MODEL` to a GPT Image model supporting the
requested dimensions. Configure these values in the Compose environment and
recreate the backend. Set `VIDEOFLOW_DISABLE_CODEX_IMAGES=1` if the selected
Codex installation cannot run its native image tool. Text planning still uses
the selected local session.

An uncertain or failed native generation stops for review to avoid a second
image call. OpenAI API usage can incur charges. Settings checks configuration
without generating an image.

### Google Gemini images (Nano Banana)

Save a Google AI Studio key under **Settings → AI connections → Google Gemini**,
or provide `GEMINI_API_KEY` to the backend, then choose **Google Gemini** as the
picture service in **Settings → AI setup**. The picker lists OpenAI, fal.ai,
OpenRouter and Google Gemini; the service chosen there is used whichever keys are
saved. With none chosen, a saved OpenAI key decides. Pictures still come from
Codex when the conversation runs on Codex.

The model picker next to the service offers Nano Banana Pro
(`gemini-3-pro-image`, the default, up to 14 reference pictures), Nano Banana 2
(`gemini-3.1-flash-image`, up to 14) and Nano Banana (`gemini-2.5-flash-image`,
up to 3; Google plans to retire it no earlier than 15 March 2027). Requests go
to `https://generativelanguage.googleapis.com/v1beta` with the key in the
`x-goog-api-key` header. Pictures are requested at Google's default 1K size and
cost about $0.134, $0.067 and $0.039 each respectively. Settings checks
configuration without generating an image.

### Google Gemini video (Gemini Omni Flash)

The same Google Gemini key also makes scene videos. In **Settings → AI setup →
Video**, choose the model **Gemini Omni Flash (Google)**. Google Gemini then
appears as its only service. It shows "(no key saved)" until the key is saved.
Google no longer offers Veo through the Gemini API: the Veo 3.1 previews shut
down on 22 October 2026, and Google names `gemini-omni-1.2-flash` as the
replacement. That is the model VideoFlow uses. It is the only clip model the
Gemini API lists (rechecked on 23 November 2026). Google offers no larger "Pro"
Omni model, and `gemini-omni-1.1-flash` shuts down on 3 December 2026, after
which Google routes it to 1.2 Flash.

Clips go to the Interactions API (`POST /v1beta/interactions`) as a background
interaction. The key travels only in the `x-goog-api-key` header. VideoFlow then
polls `GET /v1beta/interactions/{id}` every few seconds, within the usual
30-minute job limit, and saves the finished MP4. When Google keeps the clip in
its Files API instead, it is downloaded from Google's API host with the key in
the header. A redirect to any other host is followed without the key.

What a clip can be:

| Setting | Gemini Omni Flash |
|---|---|
| Length | 3–15 seconds; 3–10 seconds with a first and last frame |
| Shape | 16:9 or 9:16 |
| Size | 360p, 720p (default), 1080p or 4K (the last two are upscaled by Google) |
| Pictures | a first frame, a first and last frame, or up to 6 reference pictures |
| Sound | always on; a silent scene is asked for silence in its prompt |

A seed, voice recordings, other shapes or sizes, and longer clips are refused
before anything is sent. So is a prompt longer than 131,072 bytes, because Omni's
documented input limit is 131,072 tokens. Google documents no size limit for
inline pictures, so VideoFlow keeps them to a conservative 15 MB per clip.

When Google refuses or fails a clip, the job's error keeps everything Google said:
the HTTP status, `error.status` (for example `INVALID_ARGUMENT`), `error.code`
(for example `invalid_request`, or a number), the message, and each detail's
reason and field violations. The key, picture bytes and any echo of the prompt
are removed, and each piece is shortened. Google's generic failure ("There was a
problem processing your request") comes with no reason. For that failure the
error also lists the causes Google documents for Omni: it does not accept
pictures that contain certain recognizable real people, and it blocks prompts
that break its usage policies. VideoFlow never retries a failed clip
automatically, because a retry is billed again. The clip's **Try again** button
stays available.

Google bills the video as output tokens at $12.00 per million. The quote uses
Google's own per-second rate: about $0.023 at 360p, $0.070 at 720p, $0.104 at
1080p and $0.209 at 4K. The input prompt and pictures add well under a cent per
clip and are left out. Prices were checked on 23 November 2026.

#### Speech in Gemini Omni clips

What Google documents about spoken lines, checked on 23 November 2026:

- **Timed cues.** The Omni prompt guide (<https://aistudio.google.com/docs/omni>,
  "Prompt guide") describes sound in plain sentences ("Sound design: Gentle
  breeze, distant bird chirps. No dialogue.") and times a cue by the second ("At
  5s the chorus starts in the background audio").
- **Quotes for exact speech.** Omni's own guide gives no dialogue syntax. Google's
  video guide for Veo (<https://aistudio.google.com/docs/veo>, "Prompting for
  audio") says "Dialogue: Use quotes for specific speech". Its examples put a
  speaker label first, as in `Man: (Hand on his hunting knife) "That's no ordinary
  bear."`.
- **Languages.** Omni's technical details say: "English (EN) is fully supported,
  but other languages have not been evaluated, so they may work but results can
  vary." The pages read don't mention Chinese or Mandarin anywhere.
- **Length.** Omni makes "synchronized video and native audio up to 15 seconds
  long". The duration set in `response_format` (3–15 s) wins over any length
  written in the prompt.
- **Extending a clip.** Speech is supported when extending a clip Omni made
  itself. It is not supported when extending an uploaded clip in which someone
  talks.

Google does not document how much speech fits in a clip: there is no speaking
rate, maximum line length or words-per-second figure. Nor does it give guidance on
lip sync, on one speaker per shot or several, or on non-English dialogue, and it
has no `SFX:` or `Ambient noise:` label syntax for Omni.
(<https://aistudio.google.com/docs/omni/prompting> returned 404.)

What VideoFlow does with this:

- An Omni clip's prompt puts every line in its shot with its start time, the
  speaker, the language, and the words in quotes. For example: `At 3.5s, Jun says
  in Chinese: "那就用代码。"`.
- The prompt asks for one speaker at a time, the exact words with no translating,
  and a last line that ends before the final second. It ends with one `Sound
  design:` sentence.
- Start times come from the speech budget (`internal/speech`). The budget is an
  estimate from published speaking rates, because Google gives none:
  - Chinese at 4.2 characters a second; Japanese and Korean at 4.5.
  - English at 2.5 words a second; Spanish, French, Italian and Portuguese at 2.6;
    German at 2.3.
  - Plus about 0.35 s at each clause break and between lines.
- The budget is checked before a scene is made. A clip whose lines take longer
  than the clip is flagged "Won't fit", and **Fit script to clips** rewrites only
  the spoken lines to fit.
- Seedance clips keep their own BytePlus notation and are not given start times.

#### Keeping the Omni guide current

The Omni prompt writer reads `internal/seedance/guide/speech-omni.md` and
`internal/seedance/guide/omni-visual.md`. Their rules follow Google's official
guidance, last checked on 27 November 2026:

- Omni prompt guide: <https://aistudio.google.com/docs/omni> ("Prompt guide",
  "Limitations", "Technical details"). This is the guide for the model VideoFlow uses.
- Gemini API video page: <https://aistudio.google.com/docs/video> (the old
  `ai.google.dev/gemini-api/docs/video` redirects here). It says Veo 3.1 in the
  Gemini API was shut down on 22 October 2026, so VideoFlow routes no Veo models.
- Vertex AI Veo prompt guide:
  <https://docs.cloud.google.com/vertex-ai/generative-ai/docs/video/video-gen-prompt-guide>.
  Background only: subject, context, action, style, camera, ambiance, and
  audio in separate sentences. Its advice to avoid "no"/"don't" is for Veo's
  negative-prompt field. Omni has no such field and asks for "Do not do X" in the
  prompt.

`TestOmniGuidesFollowGoogle` (`internal/seedance/google_guide_test.go`) checks that
each file starts with its source URL and the date checked, and that the key rules are
present. It makes no network calls. When Google updates its pages, check these points
again, update the files, the dates and the test:

1. Default shots: Omni still cuts between shots unless asked for "a single continuous
   shot" / "no scene cuts".
2. Timing: second timecodes (`[0-5s]`) and "After 3 seconds, ..." still work.
3. Sound: there is still a `Sound design:` sentence, and "No dialogue." still removes
   speech.
4. Negatives: there is still no negative-prompt field, and exclusions still go in the
   prompt.
5. Dialogue: does Omni's guide now give a dialogue syntax? It currently gives none,
   and we use quotes after the speaker.
6. Languages: is English still the only evaluated language?
7. On-screen text: legible text still needs the exact words.
8. Limits: duration (3–15 s), reference images (up to 6), the input token limit
   (`internal/providers/gemini_video.go`), and the model id.

#### Sound across clips (music and ambience)

Each clip is generated separately with its own sound, so music asked of every clip
restarts at every cut. VideoFlow asks the clips of a multi-clip story for dialogue,
ambience and action sounds only, and lays one music bed under the film in the edit
(handbook, "How sound works"). What the providers document, checked on 24 November 2026:

- **Omni prompt guide** (<https://aistudio.google.com/docs/omni>). Sound is described
  in sentences ("Sound design: Gentle breeze, distant bird chirps. No dialogue.").
  Negative prompts are not supported: "you can put your negatives in the regular
  prompt: e.g., 'Do not do X'". The guide lists "No dialogue" and "No extra sound
  effects" as ways to remove sound. "No music" is not shown as an example. By default,
  "the model will try to generate an appropriate audio track". Extending a clip by 3–10
  s per turn (up to 30 s in total) "keeps video, motion, characters and audio
  coherent". Dialogue can only be extended for clips Omni made itself.
- **Gemini API video page** (<https://aistudio.google.com/docs/video>; the
  `ai.google.dev` URL redirects there). Veo 3.1 previews in the Gemini API shut down on
  22 October 2026. Omni is the replacement.
- **Vertex AI Veo prompt guide**
  (<https://docs.cloud.google.com/vertex-ai/generative-ai/docs/video/video-gen-prompt-guide>).
  "Use separate sentences in your prompt to describe the audio". Dialogue is written
  as `the man in the red hat says: Where is the rabbit?`. Veo on Vertex has a negative
  prompt field, and the guide advises naming the unwanted thing there instead of
  writing "no".
- **Google Cloud blog, "Ultimate prompting guide for Veo 3.1"**
  (<https://cloud.google.com/blog/products/ai-machine-learning/ultimate-prompting-guide-for-veo-3-1>).
  Dialogue goes in quotes. It also shows the labels `SFX:` and `Ambient noise:`. Music
  is requested in the prompt ("A swelling, gentle orchestral score begins to play").
- **Vertex "Extend Veo videos"**
  (<https://docs.cloud.google.com/vertex-ai/generative-ai/docs/video/extend-a-veo-video>).
  Omni extensions add 3–10 s using the last 10 s as context. Veo extensions add 7 s.
  The page does not say whether the audio continues.
- **Replicate, "How to prompt Veo 3"**
  (<https://replicate.com/blog/using-and-prompting-veo-3>), a community guide. Dialogue
  should be something "that can be said in just about 8 seconds". Lines that are too
  short produce "awkward silences". It suggests "(no subtitles)", and describing the
  background audio, because otherwise the model "needs to work it out". Music appears
  only when the prompt asks for it.
- **BytePlus Seedance 2.0 / 2.5 prompt guides**
  (<https://docs.byteplus.com/en/docs/modelark/seedance-2-0-prompt-guide>,
  <https://docs.byteplus.com/en/docs/modelark/seedance-2-5-prompt-guide>). The pages
  loaded only their navigation when fetched for this check. VideoFlow's playbook
  (`internal/seedance/guide`) keeps the guides' earlier wording: "No BGM; generate only
  voices, environmental sounds and action sounds." for 2.0, and a full "No music of any
  kind: …" list for 2.5.

Not documented anywhere checked:

- A "no music" phrase for Omni. VideoFlow follows the "Do not do X" rule: "No music: do
  not add background music, a score, a song or a melody".
- Audio continuity between separately generated clips.
- Keeping ambience the same across shots. VideoFlow repeats the scene's ambience words
  in every clip.
- A speaking rate or the most dialogue per clip, for Omni or Seedance. The community
  figure is about 8 s of speech per 8 s Veo clip. VideoFlow's speech budget aims for
  70–90 % of each clip and reports the breathing room kept for music.

### Google Gemini voices

The Google Gemini key also speaks narration and character lines. Choose
**Google Gemini** as the voice service in **Settings → AI setup → Voice**, or per
character in **Voices**. It shows "(no key saved)" until the key is saved. The
voice list is Google's 30 prebuilt voices, such as Kore (firm), Puck (upbeat)
and Sulafat (warm). Searching filters them by name and style, and choosing one
asks Google nothing. Google detects the language from the text.

Speech uses `gemini-3.8-flash-tts` (the default) or `gemini-3.8-flash-lite-tts`
through the Interactions API, with the key in the `x-goog-api-key` header. The
2.5 and 3.1 preview TTS models shut down on 18 December 2026 and are not offered.
Google returns WAV, which VideoFlow converts to MP3 with FFmpeg, as it keeps
every other voice line. Lines are cached by voice and text, so an unchanged line
is never paid for twice.

Google bills speech per million tokens: $0.50 for the text and $9.00 (Flash) or
$6.00 (Flash-Lite) for the audio, at 25 audio tokens per second. Both prices
double on 1 January 2027, and the cost page uses the price in force on the day
the line was made. A ten-second line costs about $0.002. A character's voice
sample can be spoken by a Gemini voice, the same as with the other services.

### Google Gemini listening (caption timing)

Captions on clips with their own sound are placed where the words are actually
heard. VideoFlow listens to the clip once and remembers the answer. **Settings →
AI setup → Listening to audio** chooses who listens: OpenAI (`whisper-1`) or
Google Gemini (`gemini-3.5-transcribe`, with word-level timestamps, on the
Gemini key). A service without a key shows "(no key saved)". With none chosen,
OpenAI listens when its key is saved, and otherwise Google Gemini does.

Gemini receives the clip's audio inline as WAV through the Interactions API,
with the key in the `x-goog-api-key` header. The script still supplies the
words, and only the times are used. Google notes that word timestamps can lower
transcription accuracy, and that they cannot be combined with a vocabulary
hint, so none is sent. It costs about $0.005 per minute of audio (Google's
estimate of $0.003 in plus $0.002 out).

Looking at pictures uses the active local AI session (`Codex`, `Claude Code`, or `Gemini (AGY)`), so no separate OpenRouter vision key is required.
