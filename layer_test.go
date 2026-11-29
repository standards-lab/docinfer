package docinfer_test

import (
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai/aitest"
)

func TestRunSkipExtractsTheLayer(t *testing.T) {
	e := pipelinetest.ServeLayers(t, aitest.ChatReply{Text: pipelinetest.Description}, func(req aitest.ChatRequest) aitest.Reply {
		pipelinetest.CheckExtractRequest(t, req, pipelinetest.AboveLayer)
		return aitest.ChatReply{Chunks: pipelinetest.ExtractPieces, PromptTokens: 20, CompletionTokens: 9}
	})
	cfg := pipelinetest.LayerConfig(t, e, pipelinetest.LayerThreshold, 4, true)
	content := dispatch.NewMemoryContent()
	inputs := pipelinetest.Seq(pipelinetest.LayerText(t, content, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, content, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1))

	o := pipelinetest.Collect(t, extractPipeline(t, cfg).Run(t.Context(), content, inputs, pipelinetest.Extracting(false)))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if n := e.Vision.Load(); n != 0 {
		t.Errorf("%d vision requests, want none", n)
	}
	if infs := pipelinetest.VisionInferences(o); len(infs) != 0 {
		t.Errorf("vision inferences %+v, want none", infs)
	}
	if inf := oneExtraction(t, o, pipelinetest.PDFPart, pipelinetest.AboveLayer); inf.Outcome != docinfer.OutcomeExtracted || inf.Text != extractJSON {
		t.Errorf("extraction %+v, want the layer's extracted", inf)
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Extracted: 1, Requests: 1}, docinfer.Usage{Input: 20, Output: 9})
	if *o.Counts.Vision != (docinfer.VisionCounts{Skipped: 1}) || o.Counts.Texts != 1 || o.Counts.Images != 1 || o.Counts.Embedded == 0 {
		t.Errorf("counts %+v, vision %+v; want the image skipped and the text chunked", o.Counts, *o.Counts.Vision)
	}
}
