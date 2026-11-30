package docinfer_test

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
)

// See docs/development.md
var update = flag.Bool("update", false, "rewrite the golden keys for docinfer.Version")

func TestGoldenKeys(t *testing.T) {
	var got []pipelinetest.GoldenKey
	for _, g := range pipelinetest.GoldenKeys {
		g.Key = docinfer.Key(g.Identity, g.Content)
		got = append(got, g)
	}
	path := filepath.Join("testdata", "keys-v"+docinfer.Version+".json")
	if *update {
		b, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no golden keys for docinfer.Version %q: %v; write them with -update", docinfer.Version, err)
	}
	var want []pipelinetest.GoldenKey
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if len(got) != len(want) {
		t.Fatalf("%d keys, the golden file %s holds %d: change the version to change the keys", len(got), path, len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("%s key: %+v, the golden file %s has %+v: the key changed, so change the version",
				got[i].Identity.Capability, got[i], path, want[i])
		}
	}
}

func TestKey(t *testing.T) {
	id := docinfer.Identity{Capability: docinfer.CapabilityVision, Model: "m", Settings: "s"}
	key := docinfer.Key(id, pipelinetest.SHA("c"))
	if !regexp.MustCompile(`^vision/[0-9a-f]{64}$`).MatchString(key) {
		t.Fatalf("Key: %q, want vision/ and 64 lowercase hex digits", key)
	}
	if again := docinfer.Key(id, pipelinetest.SHA("c")); again != key {
		t.Errorf("Key twice: %q then %q", key, again)
	}
	others := map[string]string{
		"another capability":           docinfer.Key(docinfer.Identity{Capability: docinfer.CapabilityExtraction, Model: "m", Settings: "s"}, pipelinetest.SHA("c")),
		"another model":                docinfer.Key(docinfer.Identity{Capability: docinfer.CapabilityVision, Model: "n", Settings: "s"}, pipelinetest.SHA("c")),
		"other settings":               docinfer.Key(docinfer.Identity{Capability: docinfer.CapabilityVision, Model: "m", Settings: "t"}, pipelinetest.SHA("c")),
		"other content":                docinfer.Key(id, pipelinetest.SHA("d")),
		"model and settings shifted":   docinfer.Key(docinfer.Identity{Capability: docinfer.CapabilityVision, Model: "ms", Settings: ""}, pipelinetest.SHA("c")),
		"settings and content shifted": docinfer.Key(docinfer.Identity{Capability: docinfer.CapabilityVision, Model: "m", Settings: "s" + pipelinetest.SHA("c")[:1]}, pipelinetest.SHA("c")[1:]),
	}
	seen := map[string]string{key: "the key"}
	for name, k := range others {
		if prior, ok := seen[k]; ok {
			t.Errorf("%s gives %s's key %q", name, prior, k)
		}
		seen[k] = name
	}
}
