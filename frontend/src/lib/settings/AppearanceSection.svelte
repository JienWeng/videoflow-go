<script lang="ts">
  import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '$lib/components/ui/card';
  import { Palette, Sun, Moon, Monitor } from '@lucide/svelte';

  type Theme = 'light' | 'dark' | 'system';

  let {
    theme,
    onsetTheme
  }: {
    theme: Theme;
    onsetTheme: (t: Theme) => void;
  } = $props();

  const themes = [
    { v: 'light', label: 'Light', icon: Sun },
    { v: 'dark', label: 'Dark', icon: Moon },
    { v: 'system', label: 'System', icon: Monitor }
  ] as const;
</script>

<section id="appearance" class="settings-section">
  <Card>
    <CardHeader>
      <CardTitle role="heading" aria-level={2} class="flex items-center gap-2 text-base">
        <Palette class="size-4" />Appearance
      </CardTitle>
      <CardDescription>Choose a theme for this device.</CardDescription>
    </CardHeader>
    <CardContent>
      <div role="radiogroup" aria-label="Theme" class="flex flex-wrap gap-2">
        {#each themes as opt (opt.v)}
          {@const Icon = opt.icon}
          <button
            type="button"
            role="radio"
            aria-checked={theme === opt.v}
            class="flex items-center gap-2 rounded-lg border px-4 py-2 text-sm transition-colors {theme === opt.v
              ? 'border-primary bg-accent font-medium'
              : 'border-border hover:bg-accent/50'}"
            onclick={() => onsetTheme(opt.v)}
            tabindex={theme === opt.v ? 0 : -1}
            onkeydown={e => {
              if (['ArrowRight', 'ArrowDown', 'ArrowLeft', 'ArrowUp', 'Home', 'End'].includes(e.key)) {
                e.preventDefault();
                const options = ['light', 'dark', 'system'] as const;
                const index =
                  e.key === 'Home'
                    ? 0
                    : e.key === 'End'
                      ? 2
                      : (options.indexOf(theme) + (['ArrowRight', 'ArrowDown'].includes(e.key) ? 1 : 2)) % 3;
                onsetTheme(options[index]);
                ((e.currentTarget as HTMLElement).parentElement?.querySelectorAll('button')[index] as HTMLElement)?.focus();
              }
            }}
          >
            <Icon class="size-4" />
            {opt.label}
          </button>
        {/each}
      </div>
    </CardContent>
  </Card>
</section>
