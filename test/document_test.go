package docinfer_test

import (
	"context"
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

func TestRunDocumentReadsInferredTexts(t *testing.T) {
	transcriptText := pipelinetest.JoinedAt(t, []string{pipelinetest.Said0}).Text()
	joined := strings.Join([]string{pipelinetest.PlainText, pipelinetest.Description, transcriptText}, "\n\n")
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
	inputs := pipelinetest.Seq(pipelinetest.MetadataInput(), pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText),
		pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType), pipelinetest.WindowInput(t, content, pipelinetest.Win{Index: 0, Clip: "clip 0", Said: pipelinetest.Said0}))
	opts := docinfer.Options{Extract: new(pipelinetest.TheExtract), Document: new(pipelinetest.TheExtract)}
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, inputs, opts))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if !slices.Contains(asked, joined) {
		t.Errorf("extracted %q, none the three texts joined in pull order", asked)
	}
	inf := pipelinetest.TheDocument(t, o)
	if want := []string{pipelinetest.SHA(pipelinetest.PlainText), pipelinetest.SHA(pipelinetest.Description), pipelinetest.SHA(transcriptText)}; !slices.Equal(inf.ContentSHA256, want) ||
		inf.Outcome != docinfer.OutcomeExtracted || inf.Text != `{"total":1}` {
		t.Errorf("document inference %+v, want extracted from %v", inf, want)
	}
	if n := len(pipelinetest.Extractions(o)); n != 4 {
		t.Errorf("%d extractions, want the three sources' and the document's", n)
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Extracted: 4, Requests: 4}, docinfer.Usage{})
}

func TestRunDocumentOfNoText(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	p := pipelinetest.NewPipeline(t, pipelinetest.ExtractConfig(t, e, nil))
	content := dispatch.NewMemoryContent()
	inputs := pipelinetest.Seq(pipelinetest.MetadataInput(), pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, ""))
	o := pipelinetest.Collect(t, p.Run(t.Context(), content, inputs, pipelinetest.Documenting(false)))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if n := len(pipelinetest.Extractions(o)); n != 0 || pipelinetest.ChatRequests(e) != 0 {
		t.Errorf("%d extractions, %d requests; want neither", n, pipelinetest.ChatRequests(e))
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{}, docinfer.Usage{})
}
