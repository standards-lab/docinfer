package docinfer_test

import (
	"context"
	"encoding/json/jsontext"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
)

func TestRunSendsVisionNative(t *testing.T) {
	for _, native := range []jsontext.Value{pipelinetest.Sampling, nil} {
		t.Run(string(native), func(t *testing.T) {
			var b pipelinetest.Bodies
			e := aitest.Serve(t, aitest.Routes{
				ChatCompletions: func(_ context.Context, req aitest.ChatRequest) aitest.Reply {
					pipelinetest.CheckVisionRequest(t, req)
					b.Record(t, req)
					return aitest.ChatReply{Text: pipelinetest.Description}
				},
				Embeddings: pipelinetest.EmbedAll,
			})
			cfg := pipelinetest.VisionConfig(t, e, nil, func(c *docinfer.Config) { c.Vision.Native = native })
			p := pipelinetest.NewPipeline(t, cfg)
			content := dispatch.NewMemoryContent()
			o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType)), docinfer.Options{}))
			if o.Err != nil {
				t.Fatal(o.Err)
			}
			pipelinetest.CheckSampling(t, b.One(t), native)

			values, err := cfg.Cache.Get(t.Context(), docinfer.Key(cfg.Vision.Identity(), pipelinetest.SHA(string(pipelinetest.ImageBytes))))
			if err != nil {
				t.Fatal(err)
			}
			if values[0] == nil {
				t.Error("the description isn't held under the identity with Native")
			}
		})
	}
}

func TestRunSendsTranscriptionNative(t *testing.T) {
	for _, native := range []jsontext.Value{pipelinetest.Sampling, nil} {
		t.Run(string(native), func(t *testing.T) {
			s := pipelinetest.SpeakerOf(ai.TranscribeChat, win0)
			s.Bodies = new(pipelinetest.Bodies)
			e := s.Serve(t)
			cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeChat, func(c *docinfer.Config) { c.Transcription.Native = native })
			o := runWindow(t, cfg, docinfer.Options{})
			if o.Err != nil {
				t.Fatal(o.Err)
			}
			pipelinetest.CheckSampling(t, s.Bodies.One(t), native)

			values, err := cfg.Cache.Get(t.Context(), docinfer.Key(cfg.Transcription.Identity(), pipelinetest.SHA(win0.Clip)))
			if err != nil {
				t.Fatal(err)
			}
			if values[0] == nil {
				t.Error("the transcript isn't held under the identity with Native")
			}
		})
	}
}

func TestNativeKeys(t *testing.T) {
	route := pipelinetest.NewClient(t, "http://localhost/v1", ai.TranscribeRoute)
	chat := pipelinetest.NewClient(t, "http://localhost/v1", ai.TranscribeChat)
	identities := map[docinfer.Capability]func(native jsontext.Value) docinfer.Identity{
		docinfer.CapabilityVision: func(native jsontext.Value) docinfer.Identity {
			return docinfer.Vision{Client: route, Model: "m", Served: "s", MaxTokens: 1, Native: native}.Identity()
		},
		docinfer.CapabilityTranscription: func(native jsontext.Value) docinfer.Identity {
			return docinfer.Transcription{Client: chat, Model: "m", Served: "s", MaxTokens: 1, Native: native}.Identity()
		},
		docinfer.CapabilityExtraction: func(native jsontext.Value) docinfer.Identity {
			return docinfer.Extraction{Client: route, Model: "m", Served: "s", MaxTokens: 1, Native: native}.Identity(pipelinetest.TheExtract)
		},
	}
	base := `{"temperature":0.2,"top_k":64,"options":{"min_p":0.05,"stop":["\n"]}}`
	same := []string{
		"{ \"temperature\": 0.2,\n\t\"top_k\": 64, \"options\": {\"min_p\": 0.05, \"stop\": [ \"\\n\" ]} }",
		`{"options":{"stop":["\n"],"min_p":0.05},"top_k":64,"temperature":0.2}`,
		`{"temperature":0.2,"top_k":64,"options":{"min_p":0.05,"stop":["\u000a"]}}`,
	}
	differ := []string{
		``,
		`{}`,
		`{"temperature":0.3,"top_k":64,"options":{"min_p":0.05,"stop":["\n"]}}`,
		`{"temperature":0.20,"top_k":64,"options":{"min_p":0.05,"stop":["\n"]}}`,
		`{"temperature":0.2,"top_k":64,"options":{"min_p":0.05,"stop":["\n"]},"seed":9007199254740993}`,
		`{"temperature":0.2,"top_k":64,"options":{"min_p":0.05,"stop":["\n"]},"seed":9007199254740992}`,
	}
	content := pipelinetest.SHA("content")
	for capability, identity := range identities {
		key := docinfer.Key(identity(jsontext.Value(base)), content)
		for _, s := range same {
			if docinfer.Key(identity(jsontext.Value(s)), content) != key {
				t.Errorf("%s: Native %s keys apart from %s", capability, s, base)
			}
		}
		seen := map[string]string{key: base}
		for _, s := range differ {
			k := docinfer.Key(identity(jsontext.Value(s)), content)
			if prior, ok := seen[k]; ok {
				t.Errorf("%s: Native %q keys the same as %q", capability, s, prior)
			}
			seen[k] = s
		}
	}
}

func TestIdentityLeavesNativeAsGiven(t *testing.T) {
	native := jsontext.Value(`{ "top_k": 64, "temperature": 0.2 }`)
	given := string(native)
	v := docinfer.Vision{Model: "m", Served: "s", MaxTokens: 1, Native: native}
	want := `{"request":"2","prompt":"","max_tokens":1,"effort":"","max_pixels":0,"native":{"temperature":0.2,"top_k":64}}`
	if got := v.Identity().Settings; got != want {
		t.Errorf("settings %s, want %s", got, want)
	}
	if string(native) != given {
		t.Errorf("Identity rewrote Native to %s", native)
	}
}

func TestProfileHoldsNative(t *testing.T) {
	cfg := validConfig(t)
	vision, extraction := jsontext.Value(`{"top_k": 64, "temperature": 0.2}`), jsontext.Value(`{"temperature":0}`)
	transcription := jsontext.Value(`{"temperature":0}`)
	cfg.Vision.Native, cfg.Transcription.Native, cfg.Extraction.Native = vision, transcription, extraction
	p, err := docinfer.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	copy(vision, `{"top_k": 32`)
	copy(transcription, `{"temperature":1}`)
	copy(extraction, `{"temperature":1}`)
	pr := p.Profile()
	if want := `{"request":"2","prompt":"Describe the image.","max_tokens":2,"effort":"low","max_pixels":0,"native":{"temperature":0.2,"top_k":64}}`; pr.Vision.Settings != want {
		t.Errorf("Profile.Vision's settings %s, want %s", pr.Vision.Settings, want)
	}
	if want := `{"request":"4","mode":"route","prompt":"","instruction":` + pipelinetest.Instruction("en") +
		`,"language":"en","max_tokens":0,"native":{"temperature":0}}`; pr.Transcription.Settings != want {
		t.Errorf("Profile.Transcription's settings %s, want %s", pr.Transcription.Settings, want)
	}
	if want := `{"request":"2","combine":"1","max_tokens":2,"effort":"medium","native":{"temperature":0}}`; pr.Extraction.Settings != want {
		t.Errorf("Profile.Extraction's settings %s, want %s", pr.Extraction.Settings, want)
	}
}

func TestNewRefusesNative(t *testing.T) {
	bad := []string{`[]`, `"temperature"`, `0.2`, `null`, `{"temperature":0.2,"temperature":0.3}`, `{"temperature":}`, `{`}
	fields := []struct {
		field string
		set   func(*docinfer.Config, jsontext.Value)
	}{
		{"Vision.Native", func(c *docinfer.Config, v jsontext.Value) { c.Vision.Native = v }},
		{"Transcription.Native", func(c *docinfer.Config, v jsontext.Value) { c.Transcription.Native = v }},
		{"Extraction.Native", func(c *docinfer.Config, v jsontext.Value) { c.Extraction.Native = v }},
	}
	for _, f := range fields {
		for _, native := range bad {
			t.Run(f.field+"="+native, func(t *testing.T) {
				cfg := validConfig(t)
				f.set(&cfg, jsontext.Value(native))
				refused(t, cfg, f.field)
			})
		}
		t.Run(f.field+"=empty", func(t *testing.T) {
			cfg := validConfig(t)
			f.set(&cfg, jsontext.Value(""))
			if _, err := docinfer.New(cfg); err != nil {
				t.Errorf("New with an empty %s: %v", f.field, err)
			}
		})
	}
}
