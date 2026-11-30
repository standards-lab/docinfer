package docinfer_test

import (
	"reflect"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/go-ai/aitest"
)

func TestRunExtractionRepetition(t *testing.T) {
	head, unit := `{"rows":[`, `"a b",`
	chunks := []string{head}
	for range 60 {
		chunks = append(chunks, unit)
	}
	kept := head + unit
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: extractRoute(t, pipelinetest.PlainText, aitest.ChatReply{Chunks: chunks, Finish: "length", CompletionTokens: pipelinetest.ExtractTokens}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	cfg := pipelinetest.ExtractConfig(t, e, nil)
	p := extractPipeline(t, cfg)
	o := runText(t, p, pipelinetest.Extracting(false))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText); inf.Outcome != docinfer.OutcomeIncomplete ||
		inf.Reason != "repetition" || inf.Text != kept || inf.TextSHA256 != pipelinetest.SHA(kept) {
		t.Errorf("extraction %+v, want incomplete for repetition, its text %q", inf, kept)
	}
	if h := heldExtraction(t, cfg.Cache, pipelinetest.PlainText); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Text: kept, Incomplete: "repetition"}) {
		t.Errorf("held %+v, want the trimmed text and repetition", h)
	}
}
