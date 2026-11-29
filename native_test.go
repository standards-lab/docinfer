package docinfer_test

import (
	"context"
	"encoding/json/jsontext"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai/aitest"
)

func TestRunSendsExtractionNative(t *testing.T) {
	for _, native := range []jsontext.Value{pipelinetest.Sampling, nil} {
		t.Run(string(native), func(t *testing.T) {
			var b pipelinetest.Bodies
			e := aitest.Serve(t, aitest.Routes{
				ChatCompletions: func(_ context.Context, req aitest.ChatRequest) aitest.Reply {
					pipelinetest.CheckExtractRequest(t, req, pipelinetest.PlainText)
					b.Record(t, req)
					return aitest.ChatReply{Chunks: pipelinetest.ExtractPieces}
				},
				Embeddings: pipelinetest.EmbedAll,
			})
			cfg := pipelinetest.ExtractConfig(t, e, func(c *docinfer.Config) { c.Extraction.Native = native })
			p := extractPipeline(t, cfg)
			content := dispatch.NewMemoryContent()
			in := pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText)
			o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(in), pipelinetest.Extracting(false)))
			if o.Err != nil {
				t.Fatal(o.Err)
			}
			pipelinetest.CheckSampling(t, b.One(t), native)

			values, err := cfg.Cache.Get(t.Context(), docinfer.Key(cfg.Extraction.Identity(pipelinetest.TheExtract), pipelinetest.SHA(pipelinetest.PlainText)))
			if err != nil {
				t.Fatal(err)
			}
			if values[0] == nil {
				t.Error("the extraction isn't held under the identity with Native")
			}
		})
	}
}
