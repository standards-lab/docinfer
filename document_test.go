package docinfer_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
	"github.com/standards-lab/go-ai/protocol"
)

func documentRoute(t *testing.T, text string, reply aitest.Reply) func(context.Context, aitest.ChatRequest) aitest.Reply {
	return func(_ context.Context, req aitest.ChatRequest) aitest.Reply {
		pipelinetest.CheckExtractRequest(t, req, text)
		if strings.Contains(string(req.Body), "report.docx") {
			t.Error("the document's request holds the metadata text")
		}
		return reply
	}
}

func documentInputs(t *testing.T, content *dispatch.MemoryContent) func() []docinfer.Input {
	return func() []docinfer.Input {
		return []docinfer.Input{
			pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText),
			pipelinetest.MetadataInput(),
			pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.MarkdownOutput, ""),
			pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.MarkdownOutput, pipelinetest.Markdown),
		}
	}
}

func TestRunExtractsDocument(t *testing.T) {
	joined := pipelinetest.PlainText + "\n\n" + pipelinetest.Markdown
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: documentRoute(t, joined, aitest.ChatReply{Chunks: pipelinetest.ExtractPieces, PromptTokens: 30, CompletionTokens: 9}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	cfg := pipelinetest.ExtractConfig(t, e, nil)
	p := extractPipeline(t, cfg, 0, 500*time.Millisecond, time.Second, 1200*time.Millisecond)
	content := dispatch.NewMemoryContent()
	inputs := documentInputs(t, content)

	o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs()...), pipelinetest.Documenting(false)))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	inf := pipelinetest.TheDocument(t, o)
	if !slices.Equal(inf.ContentSHA256, []string{pipelinetest.SHA(pipelinetest.PlainText), pipelinetest.SHA(pipelinetest.Markdown)}) || inf.Outcome != docinfer.OutcomeExtracted ||
		inf.Text != extractJSON || inf.TextSHA256 != pipelinetest.SHA(extractJSON) || inf.Held || inf.Usage != (docinfer.Usage{Input: 30, Output: 9}) {
		t.Errorf("document inference %+v, want extracted from the two texts in pull order", inf)
	}
	if got, want := pipelinetest.Deltas(t, o, joined), []string{pipelinetest.ExtractPieces[0], pipelinetest.ExtractPieces[1] + pipelinetest.ExtractPieces[2]}; !slices.Equal(got, want) {
		t.Errorf("progress %q, want %q", got, want)
	}
	if h := heldExtraction(t, cfg.Cache, joined); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Text: extractJSON}) {
		t.Errorf("held %+v, want the document's JSON", h)
	}
	if n := pipelinetest.ChatRequests(e); n != 1 {
		t.Errorf("%d extraction requests, want the document's alone", n)
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Extracted: 1, Requests: 1}, docinfer.Usage{Input: 30, Output: 9})

	o = pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs()...), pipelinetest.Documenting(false)))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if inf := pipelinetest.TheDocument(t, o); inf.Outcome != docinfer.OutcomeExtracted || !inf.Held || inf.Text != extractJSON ||
		inf.Usage != (docinfer.Usage{}) {
		t.Errorf("the held document %+v, want extracted, held, with no usage", inf)
	}
	if len(o.Progress) != 0 {
		t.Errorf("a held document yielded progress %+v", o.Progress)
	}
	if n := pipelinetest.ChatRequests(e); n != 1 {
		t.Errorf("%d extraction requests after the second run, want the first run's one", n)
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Extracted: 1, Held: 1}, docinfer.Usage{})
}

func TestRunDocumentFailureTable(t *testing.T) {
	partial := strings.Join(pipelinetest.ExtractPieces[:2], "")
	refusedStatus := (&ai.APIError{Status: 422, Message: "text refused"}).Error()
	cases := []struct {
		name   string
		reply  aitest.Reply
		final  bool
		want   docinfer.Outcome
		reason string
		text   string
		held   *docinfer.Held
		usage  docinfer.Usage
	}{
		{"refusal", aitest.ChatReply{Refusal: extractRefuse, PromptTokens: 20, CompletionTokens: 4}, false,
			docinfer.OutcomeRefused, extractRefuse, "", &docinfer.Held{Refused: extractRefuse}, docinfer.Usage{Input: 20, Output: 4}},
		{"refused status", aitest.ErrorReply{Status: 422, Message: "text refused"}, false,
			docinfer.OutcomeRefused, refusedStatus, "", &docinfer.Held{Refused: refusedStatus}, docinfer.Usage{}},
		{"incomplete", aitest.ChatReply{Chunks: pipelinetest.ExtractPieces[:2], Finish: "length", CompletionTokens: pipelinetest.ExtractTokens}, false,
			docinfer.OutcomeIncomplete, string(protocol.ReasonMaxOutputTokens), partial,
			&docinfer.Held{Text: partial, Incomplete: string(protocol.ReasonMaxOutputTokens)}, docinfer.Usage{Output: pipelinetest.ExtractTokens}},
		{"failed final", aitest.ErrorReply{Status: 500, Message: "broke"}, true,
			docinfer.OutcomeFailed, "500 Internal Server Error: broke", "", nil, docinfer.Usage{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{ChatCompletions: documentRoute(t, pipelinetest.PlainText, tc.reply), Embeddings: pipelinetest.EmbedAll})
			cfg := pipelinetest.ExtractConfig(t, e, nil)
			content := dispatch.NewMemoryContent()
			inputs := pipelinetest.Seq(pipelinetest.MetadataInput(), pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText))
			o := pipelinetest.Collect(t, extractPipeline(t, cfg).Run(t.Context(), content, inputs, pipelinetest.Documenting(tc.final)))
			if o.Err != nil {
				t.Fatal(o.Err)
			}
			inf := pipelinetest.TheDocument(t, o)
			if inf.Outcome != tc.want || !strings.Contains(inf.Reason, tc.reason) || inf.Text != tc.text || inf.Held {
				t.Errorf("document inference %+v, want %s for %q, text %q", inf, tc.want, tc.reason, tc.text)
			}
			if h := heldExtraction(t, cfg.Cache, pipelinetest.PlainText); !reflect.DeepEqual(h, tc.held) {
				t.Errorf("held %+v, want %+v", h, tc.held)
			}
			var xc docinfer.ExtractionCounts
			switch tc.want {
			case docinfer.OutcomeRefused:
				xc.Refused = 1
			case docinfer.OutcomeIncomplete:
				xc.Incomplete = 1
			case docinfer.OutcomeFailed:
				xc.Failed = 1
			}
			xc.Requests = 1
			pipelinetest.CheckExtractionCounts(t, o, xc, tc.usage)
		})
	}
}

func TestRunDocumentFailedStops(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: documentRoute(t, pipelinetest.PlainText, aitest.ErrorReply{Status: 500, Message: "broke"}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	cfg := pipelinetest.ExtractConfig(t, e, nil)
	content := dispatch.NewMemoryContent()
	inputs := pipelinetest.Seq(pipelinetest.MetadataInput(), pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText))
	o := pipelinetest.Collect(t, extractPipeline(t, cfg).Run(t.Context(), content, inputs, pipelinetest.Documenting(false)))
	if o.Err == nil || docinfer.Permanent(o.Err) {
		t.Fatalf("Run: %v, want an error that isn't permanent", o.Err)
	}
	if o.Counts != nil || len(pipelinetest.Extractions(o)) > 0 {
		t.Error("a stopped run yielded the document or counts")
	}
	if h := heldExtraction(t, cfg.Cache, pipelinetest.PlainText); h != nil {
		t.Errorf("a stopped run held %+v", h)
	}
}
