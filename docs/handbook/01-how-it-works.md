# 1. How VideoFlow works

[Handbook](README.md) · Next: [Install](02-installation.md)

VideoFlow is a local video production workspace. Your database and media files live on your computer. AI generation sends prompts and selected references to configured external providers; local storage does not mean offline AI.

## The working model

A **project** contains a story, its reusable people and objects, and its output history. A **script** is divided into **scenes**. Each scene has ordered **shots** that describe individual beats. **Characters** record appearance and behavior; **assets** hold reference files and generated media. A **storyboard** is an image contact sheet showing planned shots. A **render job** asks a provider for video, and an **output** is the downloaded result.

```mermaid
flowchart LR
  Idea --> Script --> Scenes --> Shots --> Storyboard --> Job --> Output
  Characters --> Scenes
  Assets --> Shots
  Style --> Storyboard
  Output --> QA
  Output --> Captions
```

The diagram shows application relationships. Configured image-capable and video-capable routes (see [Provider routing](../PROVIDERS.md)) send selected character/location/prop references and scene photos according to the active render plan (`first_frame` / photo-first, chained tail frame, or `references` mode). Text-only video models generate from the prompt without image references. Provider capability still determines what the generated video follows.

## Two ways to work

**Create story / Full auto** runs the script, scene, shot, dialogue, character-sheet, scene-picture, and render-submission stages (and in Full auto, joins clips with captions and a music bed in the composition editor before exporting). Before starting, review the preflight summary for the selected routes, format, duration, resolution, reference limit, and audio support. Preflight checks configuration without contacting providers.

**Advanced** exposes the same stored work in Scenes, Characters, Assets, and Studio. Use it to inspect the script, correct identities, adjust shot durations, and recover intermediate work. Changes to a scene do not rewrite an already generated video. Generate another take after editing.

## The philosophy in practice

1. Write a clear intent: subject, action, setting, audience, style, and language.
2. Establish reusable character and style information before repeated generations.
3. Review inexpensive text artifacts before paying for image and video work.
4. Treat generated outputs as takes. Preview them, inspect QA, and select deliberately.
5. Keep intermediate work and use targeted retries instead of restarting the whole story.

Schema validation checks that AI replies have the expected structure. It cannot guarantee that the story makes sense, the provider follows every visual instruction, or the resulting speech matches the script. Human review remains part of the workflow.

For contributors, [Working philosophy](../working-philosophy.md) turns these principles into implementation rules and release criteria.
