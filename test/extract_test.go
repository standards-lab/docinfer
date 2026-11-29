package docinfer_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
)

func TestRunExtractsInferredTexts(t *testing.T) {
	var (
		mu    sync.Mutex
		asked []string
	)
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: func(_ context.Context, req aitest.ChatRequest) aitest.Reply {
			if !req.Stream {
				return aitest.ChatReply{Text: pipelinetest.Description}
			}
			text := req.Messages[len(req.Messages)-1].Text
			pipelinetest.CheckExtractRequest(t, req, text)
			mu.Lock()
			asked = append(asked, text)
			mu.Unlock()
			return aitest.ChatReply{Chunks: []string{`{"total":1}`}}
		},
		Transcriptions: func(context.Context, aitest.TranscriptionRequest) aitest.Reply {
			return aitest.TranscriptionReply{Text: pipelinetest.Said0}
		},
		Embeddings: pipelinetest.EmbedAll,
	})
	client := pipelinetest.NewClient(t, e.URL(), ai.TranscribeRoute)
	cfg := pipelinetest.ExtractConfig(t, e, func(c *docinfer.Config) {
		c.Vision = &docinfer.Vision{Client: client, Model: pipelinetest.VisionModel, Served: pipelinetest.VisionServed, MaxTokens: pipelinetest.VisionTokens}
		c.Transcription = &docinfer.Transcription{Client: client, Model: pipelinetest.TranscriptionModel, Served: pipelinetest.TranscriptionServed}
	})
	content := dispatch.NewMemoryContent()
	inputs := pipelinetest.Seq(pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType), pipelinetest.WindowInput(t, content, pipelinetest.Win{Index: 0, Clip: "clip 0", Said: pipelinetest.Said0}),
		pipelinetest.MetadataInput())
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, inputs, pipelinetest.Extracting(false)))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	transcriptText := pipelinetest.JoinedAt(t, []string{pipelinetest.Said0}).Text()
	slices.Sort(asked)
	if want := []string{pipelinetest.Description, transcriptText}; !slices.Equal(asked, slices.Sorted(slices.Values(want))) {
		t.Errorf("extracted %q, want the description and the transcript", asked)
	}
	infs := pipelinetest.Extractions(o)
	if len(infs) != 2 {
		t.Fatalf("%d extractions, want 2", len(infs))
	}
	for _, want := range []struct {
		part dispatch.Part
		text string
	}{{pipelinetest.ChildPart, pipelinetest.Description}, {pipelinetest.AudioPart, transcriptText}} {
		if !slices.ContainsFunc(infs, func(inf docinfer.Inference) bool {
			return inf.Part == want.part.ID && slices.Equal(inf.ContentSHA256, []string{pipelinetest.SHA(want.text)}) &&
				inf.Outcome == docinfer.OutcomeExtracted && inf.Text == `{"total":1}`
		}) {
			t.Errorf("no extraction of %q on part %s among %+v", want.text, want.part.ID, infs)
		}
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Extracted: 2, Requests: 2}, docinfer.Usage{})
}

func unpulled(t *testing.T) iter.Seq2[docinfer.Input, error] {
	return func(func(docinfer.Input, error) bool) {
		t.Error("Run pulled an input")
	}
}

func TestRunRefusesExtract(t *testing.T) {
	cases := []struct {
		name    string
		extract docinfer.Extract
	}{
		{"no name", docinfer.Extract{Prompt: pipelinetest.ExtractPrompt, Schema: pipelinetest.ExtractSchema}},
		{"name with a space", docinfer.Extract{Name: "invoice total", Prompt: pipelinetest.ExtractPrompt, Schema: pipelinetest.ExtractSchema}},
		{"name too long", docinfer.Extract{Name: strings.Repeat("n", 65), Prompt: pipelinetest.ExtractPrompt, Schema: pipelinetest.ExtractSchema}},
		{"no prompt", docinfer.Extract{Name: pipelinetest.ExtractName, Schema: pipelinetest.ExtractSchema}},
		{"prompt not UTF-8", docinfer.Extract{Name: pipelinetest.ExtractName, Prompt: "total \xff", Schema: pipelinetest.ExtractSchema}},
		{"no schema", docinfer.Extract{Name: pipelinetest.ExtractName, Prompt: pipelinetest.ExtractPrompt}},
		{"schema not an object", docinfer.Extract{Name: pipelinetest.ExtractName, Prompt: pipelinetest.ExtractPrompt, Schema: jsontext.Value(`["total"]`)}},
		{"schema not JSON", docinfer.Extract{Name: pipelinetest.ExtractName, Prompt: pipelinetest.ExtractPrompt, Schema: jsontext.Value(`{"type":`)}},
		{"schema of duplicate members", docinfer.Extract{Name: pipelinetest.ExtractName, Prompt: pipelinetest.ExtractPrompt,
			Schema: jsontext.Value(`{"type":"object","type":"string"}`)}},
	}
	for _, tc := range cases {
		for scope, opts := range scopedOptions(&tc.extract) {
			t.Run(scope+"/"+tc.name, func(t *testing.T) {
				e := aitest.Serve(t, aitest.Routes{})
				p := pipelinetest.NewPipeline(t, pipelinetest.ExtractConfig(t, e, nil))
				o := pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), unpulled(t), opts))
				if !errors.Is(o.Err, docinfer.ErrRequest) || !docinfer.Permanent(o.Err) || !strings.Contains(o.Err.Error(), scope) {
					t.Errorf("Run: %v, want a permanent error matching ErrRequest naming %s", o.Err, scope)
				}
				if o.Results != 1 || len(e.Requests()) != 0 {
					t.Errorf("%d results, %d requests; want the error alone, nothing asked", o.Results, len(e.Requests()))
				}
			})
		}
	}
	for _, name := range []string{"n", strings.Repeat("n-_9", 16)} {
		x := docinfer.Extract{Name: name, Prompt: pipelinetest.ExtractPrompt, Schema: pipelinetest.ExtractSchema}
		e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
		p := pipelinetest.NewPipeline(t, pipelinetest.ExtractConfig(t, e, nil))
		if o := pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), pipelinetest.Seq(pipelinetest.MetadataInput()), docinfer.Options{Extract: &x})); o.Err != nil {
			t.Errorf("Run with the name %q: %v", name, o.Err)
		}
	}
}

func TestRunExtractionNotConfigured(t *testing.T) {
	for scope, opts := range scopedOptions(new(pipelinetest.TheExtract)) {
		t.Run(scope, func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{})
			p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, nil))
			o := pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), unpulled(t), opts))
			if o.Err == nil || !docinfer.Permanent(o.Err) || !strings.Contains(o.Err.Error(), "Config.Extraction") {
				t.Errorf("Run: %v, want a permanent error naming Config.Extraction", o.Err)
			}
			if o.Results != 1 || len(e.Requests()) != 0 {
				t.Errorf("%d results, %d requests; want the error alone, nothing asked", o.Results, len(e.Requests()))
			}
		})
	}
}

func TestRunAcceptsDocumentAndTimeline(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	p := pipelinetest.NewPipeline(t, pipelinetest.ExtractConfig(t, e, nil))
	opts := docinfer.Options{Document: new(pipelinetest.TheExtract), Timeline: new(pipelinetest.TheExtract)}
	if o := pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), pipelinetest.Seq(pipelinetest.MetadataInput()), opts)); o.Err != nil {
		t.Errorf("Run with Document and Timeline: %v", o.Err)
	}
}

func scopedOptions(e *docinfer.Extract) map[string]docinfer.Options {
	return map[string]docinfer.Options{
		"Extract":  {Extract: e},
		"Document": {Document: e},
		"Timeline": {Timeline: e},
	}
}
