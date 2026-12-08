package seedance

import (
	"strings"
	"testing"
)

func TestGenericDialectUsesNaturalLanguageWithoutSeedanceTags(t *testing.T) {
	c := Clip{
		Family:     "fal-ai/kling-video/v2/master/image-to-video",
		Style:      "Cinematic 35mm photography",
		Summary:    "Lin walks into the neon café",
		Language:   "Mandarin",
		Audio:      Native,
		VoiceTrack: true,
		Cast: []Character{
			{Name: "Lin", Look: "young woman in a trench coat"},
		},
		References: []Reference{
			{Kind: "character", Name: "Lin"},
			{Kind: "place", Name: "Neon Cafe"},
		},
		Voices: []string{"Lin"},
		Shots: []Shot{
			{Seconds: 5, Framing: "medium shot", Move: "slow push-in", Action: "Lin pushes open the glass door and looks inside"},
		},
		Lines: []Line{
			{Speaker: "Lin", Text: "我到了。", Shot: 1, Language: "Chinese"},
		},
	}

	prompt := Compose(c)
	if strings.Contains(prompt, "@Image") || strings.Contains(prompt, "@Audio") {
		t.Fatalf("generic dialect emitted Seedance tags:\n%s", prompt)
	}
	if strings.Contains(prompt, "镜头1") {
		t.Fatalf("generic dialect forced Chinese template despite English shots:\n%s", prompt)
	}
	if !strings.Contains(prompt, `Lin says in Chinese: "我到了。"`) {
		t.Fatalf("generic dialect missing natural dialogue line:\n%s", prompt)
	}
	if !strings.Contains(prompt, "The first reference image shows the character Lin") {
		t.Fatalf("generic dialect missing natural reference description:\n%s", prompt)
	}
	if err := Check(c, prompt); err != nil {
		t.Fatalf("generic dialect prompt failed Check: %v\n%s", err, prompt)
	}
	if err := Check(c, prompt+" Using @Image 1."); err == nil {
		t.Fatal("Check accepted @Image tag on generic dialect")
	}
	if err := Check(c, prompt+" Using @Audio 1."); err == nil {
		t.Fatal("Check accepted @Audio tag on generic dialect")
	}

	system, facts := Brief(c)
	if strings.Contains(system, "`@Image 1`") || strings.Contains(facts, `"tag": "@Image 1"`) || strings.Contains(facts, "@Audio 1") {
		t.Fatalf("generic dialect Brief leaked Seedance tags:\n%s\n%s", system, facts)
	}
	if got := strings.Join(Sections(c), ","); strings.Contains(got, "bindings") || strings.Contains(got, "references") {
		t.Fatalf("generic dialect loaded Seedance reference playbook sections: %s", got)
	}
}

func TestSeedancePromptLanguageEnglishHonoredForChineseSummary(t *testing.T) {
	c := Clip{
		Family:         "seedance-2.0",
		PromptLanguage: "en",
		Style:          "Film noir",
		Summary:        "陈伟在雨夜天台等待。",
		Audio:          Native,
		Shots: []Shot{
			{Seconds: 5, Framing: "wide shot", Move: "fixed camera", Action: "陈伟站在霓虹灯牌下。"},
		},
	}
	prompt := Compose(c)
	if strings.Contains(prompt, "镜头1") || !strings.Contains(prompt, "Shot 1:") {
		t.Fatalf("expected English template when PromptLanguage=en on Seedance, got:\n%s", prompt)
	}
}
