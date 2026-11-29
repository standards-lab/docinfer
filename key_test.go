package docinfer_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/standards-lab/docinfer/internal/pipelinetest"
)

var combineInstructions = map[string]string{
	"1": "6a690323171d7832fe474d83aa0c52c5d0df5d28b062556b8d3f970946388f59",
}

func TestGoldenCombine(t *testing.T) {
	replies := []string{`{"total":1}`, `{"total":2}`, `{"total":3}`}
	s := &windowServer{window: windowReplies(replies...), combine: combineReplies(11)}
	_, _, cfg := runWindows(t, s, windowBound, false)
	var settings struct {
		Combine string `json:"combine"`
	}
	profile := pipelinetest.NewPipeline(t, cfg).Profile().Extraction.Settings
	if err := json.Unmarshal([]byte(profile), &settings); err != nil {
		t.Fatalf("Profile.Extraction's settings %s: %v", profile, err)
	}
	if settings.Combine != combineVersion {
		t.Fatalf("Profile reports combine version %q, the tests key combines by %q", settings.Combine, combineVersion)
	}
	if h := heldUnder(t, cfg.Cache, combineID, parts(replies...)); h == nil {
		t.Errorf("no combine held under %+v", combineID)
	}
	member := `"combine":"` + settings.Combine + `"`
	if !slices.ContainsFunc(pipelinetest.GoldenKeys, func(g pipelinetest.GoldenKey) bool { return strings.Contains(g.Identity.Settings, member) }) {
		t.Errorf("combine version %q has no golden key: a new combine version adds its golden key", settings.Combine)
	}
	want, ok := combineInstructions[settings.Combine]
	if !ok {
		t.Fatalf("combine version %q pins no instruction: a new combine version adds its instruction's SHA-256", settings.Combine)
	}
	if len(s.instructions) != 1 {
		t.Fatalf("%d combine requests, want 1", len(s.instructions))
	}
	if got := pipelinetest.SHA(s.instructions[0]); got != want {
		t.Errorf("combine instruction's SHA-256 %s, combine version %q pins %s: the instruction changed, so change the version",
			got, settings.Combine, want)
	}
}
