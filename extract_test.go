package docinfer_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
	"github.com/standards-lab/go-ai/format/completions"
	"github.com/standards-lab/go-ai/protocol"
)

const (
	extractRefuse = "I can't extract from this."
)

var (
	extractJSON = strings.Join(pipelinetest.ExtractPieces, "")
	extractID   = docinfer.Extraction{Model: pipelinetest.ExtractModel, Served: pipelinetest.ExtractServed, MaxTokens: pipelinetest.ExtractTokens, Reasoning: protocol.ReasoningEffortLow}.Identity(pipelinetest.TheExtract)
)

func extractPipeline(t *testing.T, cfg docinfer.Config, times ...time.Duration) *docinfer.Pipeline {
	t.Helper()
	p := pipelinetest.NewPipeline(t, cfg)
	if len(times) == 0 {
		times = []time.Duration{0}
	}
	epoch := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var calls atomic.Int64
	docinfer.SetClock(p, func() time.Time {
		i := min(int(calls.Add(1))-1, len(times)-1)
		return epoch.Add(times[i])
	})
	return p
}

func extractRoute(t *testing.T, text string, reply aitest.Reply) func(context.Context, aitest.ChatRequest) aitest.Reply {
	return func(_ context.Context, req aitest.ChatRequest) aitest.Reply {
		pipelinetest.CheckExtractRequest(t, req, text)
		return reply
	}
}

func heldExtraction(t *testing.T, cache docinfer.Cache, text string) *docinfer.Held {
	t.Helper()
	return heldUnder(t, cache, extractID, text)
}

func oneExtraction(t *testing.T, o pipelinetest.Outcome, part dispatch.Part, text string) docinfer.Inference {
	t.Helper()
	infs := pipelinetest.Extractions(o)
	if len(infs) != 1 {
		t.Fatalf("%d extractions, want 1", len(infs))
	}
	inf := infs[0]
	if inf.Part != part.ID || !slices.Equal(inf.ContentSHA256, []string{pipelinetest.SHA(text)}) {
		t.Errorf("extraction of part %q, content %v; want part %q, text %s", inf.Part, inf.ContentSHA256, part.ID, pipelinetest.SHA(text))
	}
	return inf
}

func runText(t *testing.T, p *docinfer.Pipeline, opts docinfer.Options) pipelinetest.Outcome {
	t.Helper()
	content := dispatch.NewMemoryContent()
	return pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText)), opts))
}

func TestRunExtracts(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: extractRoute(t, pipelinetest.PlainText, aitest.ChatReply{Chunks: pipelinetest.ExtractPieces, PromptTokens: 20, CompletionTokens: 9}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	cfg := pipelinetest.ExtractConfig(t, e, nil)
	p := extractPipeline(t, cfg, 0, 500*time.Millisecond, time.Second, 1200*time.Millisecond)
	content := dispatch.NewMemoryContent()
	inputs := func() iter.Seq2[docinfer.Input, error] {
		return pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText), pipelinetest.MetadataInput(),
			pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.MarkdownOutput, ""))
	}

	o := pipelinetest.Collect(t, p.Run(t.Context(), content, inputs(), pipelinetest.Extracting(false)))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText)
	if inf.Outcome != docinfer.OutcomeExtracted || inf.Text != extractJSON || inf.TextSHA256 != pipelinetest.SHA(extractJSON) ||
		inf.Reason != "" || inf.Held || inf.Usage != (docinfer.Usage{Input: 20, Output: 9}) || inf.Failed != nil {
		t.Errorf("extraction %+v, want extracted, its JSON, and the reply's usage", inf)
	}
	if got, want := pipelinetest.Deltas(t, o, pipelinetest.PlainText), []string{pipelinetest.ExtractPieces[0], pipelinetest.ExtractPieces[1] + pipelinetest.ExtractPieces[2]}; !slices.Equal(got, want) {
		t.Errorf("progress %q, want %q", got, want)
	}
	if h := heldExtraction(t, cfg.Cache, pipelinetest.PlainText); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Text: extractJSON}) {
		t.Errorf("held %+v, want the extraction's JSON", h)
	}
	if n := pipelinetest.ChatRequests(e); n != 1 {
		t.Errorf("%d extraction requests, want the text output's alone", n)
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Extracted: 1, Requests: 1}, docinfer.Usage{Input: 20, Output: 9})
	if o.Counts.Texts != 2 || o.Counts.Metadata != 1 || o.Counts.Embedded == 0 {
		t.Errorf("counts %+v, want the texts and the metadata chunked", o.Counts)
	}

	o = pipelinetest.Collect(t, p.Run(t.Context(), content, inputs(), pipelinetest.Extracting(false)))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText); inf.Outcome != docinfer.OutcomeExtracted || !inf.Held ||
		inf.Text != extractJSON || inf.Usage != (docinfer.Usage{}) {
		t.Errorf("the held extraction %+v, want extracted, held, with no usage", inf)
	}
	if len(o.Progress) != 0 {
		t.Errorf("a held extraction yielded progress %+v", o.Progress)
	}
	if n := pipelinetest.ChatRequests(e); n != 1 {
		t.Errorf("%d extraction requests after the second run, want the first run's one", n)
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Extracted: 1, Held: 1}, docinfer.Usage{})
}

func TestRunExtractionProgressStreams(t *testing.T) {
	gate := &aitest.Gate{}
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: extractRoute(t, pipelinetest.PlainText, aitest.ChatReply{Chunks: pipelinetest.ExtractPieces, Hold: gate, HoldAfter: 1}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	p := extractPipeline(t, pipelinetest.ExtractConfig(t, e, nil))
	content := dispatch.NewMemoryContent()
	results := p.Run(t.Context(), content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText)), pipelinetest.Extracting(false))
	first := make(chan struct{})
	done := make(chan pipelinetest.Outcome, 1)
	go func() {
		var once sync.Once
		done <- pipelinetest.Collect(t, func(yield func(docinfer.Result, error) bool) {
			for r, err := range results {
				if r.Progress != nil {
					once.Do(func() { close(first) })
				}
				if !yield(r, err) {
					return
				}
			}
		})
	}()
	gate.Await(t, 1)
	pipelinetest.Receive(t, first, "progress while the stream is held")
	gate.Open()

	o := pipelinetest.Receive(t, done, "outcome of the run")
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if got := pipelinetest.Deltas(t, o, pipelinetest.PlainText); !slices.Equal(got, pipelinetest.ExtractPieces[:1]) {
		t.Errorf("progress %q, want %q", got, pipelinetest.ExtractPieces[:1])
	}
	if inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText); inf.Outcome != docinfer.OutcomeExtracted || inf.Text != extractJSON {
		t.Errorf("extraction %+v, want the whole JSON extracted", inf)
	}
}

func TestRunExtractionRefusal(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: extractRoute(t, pipelinetest.PlainText, aitest.ChatReply{Refusal: extractRefuse, PromptTokens: 20, CompletionTokens: 4}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	cfg := pipelinetest.ExtractConfig(t, e, nil)
	p := extractPipeline(t, cfg)
	o := runText(t, p, pipelinetest.Extracting(false))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText); inf.Outcome != docinfer.OutcomeRefused || inf.Reason != extractRefuse ||
		inf.Text != "" || inf.TextSHA256 != "" || inf.Held {
		t.Errorf("extraction %+v, want refused for the refusal's text", inf)
	}
	if h := heldExtraction(t, cfg.Cache, pipelinetest.PlainText); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Refused: extractRefuse}) {
		t.Errorf("held %+v, want the refusal", h)
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Refused: 1, Requests: 1}, docinfer.Usage{Input: 20, Output: 4})

	o = runText(t, p, pipelinetest.Extracting(false))
	if inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText); o.Err != nil || inf.Outcome != docinfer.OutcomeRefused ||
		inf.Reason != extractRefuse || !inf.Held {
		t.Errorf("the second run: %v, extraction %+v; want the held refusal", o.Err, inf)
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Refused: 1, Held: 1}, docinfer.Usage{})
}

func TestRunExtractionIncomplete(t *testing.T) {
	partial := strings.Join(pipelinetest.ExtractPieces[:2], "")
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: extractRoute(t, pipelinetest.PlainText, aitest.ChatReply{Chunks: pipelinetest.ExtractPieces[:2], Finish: "length", CompletionTokens: pipelinetest.ExtractTokens}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	cfg := pipelinetest.ExtractConfig(t, e, nil)
	p := extractPipeline(t, cfg)
	o := runText(t, p, pipelinetest.Extracting(false))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText); inf.Outcome != docinfer.OutcomeIncomplete ||
		inf.Reason != string(protocol.ReasonMaxOutputTokens) || inf.Text != partial || inf.TextSHA256 != pipelinetest.SHA(partial) || inf.Held {
		t.Errorf("extraction %+v, want incomplete for max_output_tokens, its partial text kept", inf)
	}
	if h := heldExtraction(t, cfg.Cache, pipelinetest.PlainText); h == nil ||
		!reflect.DeepEqual(*h, docinfer.Held{Text: partial, Incomplete: string(protocol.ReasonMaxOutputTokens)}) {
		t.Errorf("held %+v, want the partial text and its reason", h)
	}
	pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Incomplete: 1, Requests: 1}, docinfer.Usage{Output: pipelinetest.ExtractTokens})

	o = runText(t, p, pipelinetest.Extracting(false))
	if inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText); o.Err != nil || inf.Outcome != docinfer.OutcomeIncomplete ||
		inf.Text != partial || !inf.Held {
		t.Errorf("the second run: %v, extraction %+v; want the held partial text", o.Err, inf)
	}
}

func extractStopped(t *testing.T, o pipelinetest.Outcome, e *aitest.Endpoint, cache docinfer.Cache) {
	t.Helper()
	if o.Counts != nil || len(pipelinetest.Extractions(o)) > 0 {
		t.Error("a stopped run yielded an extraction or counts")
	}
	if n := pipelinetest.ChatRequests(e); n > 1 {
		t.Errorf("%d extraction requests, want at most the one", n)
	}
	if h := heldExtraction(t, cache, pipelinetest.PlainText); h != nil {
		t.Errorf("a stopped run held %+v", h)
	}
}

func TestRunExtractionBrokenStream(t *testing.T) {
	for _, final := range []bool{false, true} {
		t.Run(fmt.Sprintf("final=%t", final), func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{
				ChatCompletions: extractRoute(t, pipelinetest.PlainText, aitest.ChatReply{Chunks: pipelinetest.ExtractPieces, BreakAfter: 2}),
				Embeddings:      pipelinetest.EmbedAll,
			})
			cfg := pipelinetest.ExtractConfig(t, e, nil)
			o := runText(t, extractPipeline(t, cfg), pipelinetest.Extracting(final))
			if !errors.Is(o.Err, io.ErrUnexpectedEOF) {
				t.Fatalf("Run over a broken stream: %v, want io.ErrUnexpectedEOF", o.Err)
			}
			if docinfer.Permanent(o.Err) {
				t.Errorf("Permanent(%v) is true", o.Err)
			}
			if got := pipelinetest.Deltas(t, o, pipelinetest.PlainText); !slices.Equal(got, pipelinetest.ExtractPieces[:1]) {
				t.Errorf("progress %q, want the first delta's, yielded before the break", got)
			}
			extractStopped(t, o, e, cfg.Cache)
		})
	}
}

func TestRunExtractionRefusedStatus(t *testing.T) {
	for _, status := range []int{400, 413, 415, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{
				ChatCompletions: extractRoute(t, pipelinetest.PlainText, aitest.ErrorReply{Status: status, Message: "text refused"}),
				Embeddings:      pipelinetest.EmbedAll,
			})
			cfg := pipelinetest.ExtractConfig(t, e, nil)
			o := runText(t, extractPipeline(t, cfg), pipelinetest.Extracting(false))
			if o.Err != nil {
				t.Fatalf("Run: %v", o.Err)
			}
			want := (&ai.APIError{Status: status, Message: "text refused"}).Error()
			if inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText); inf.Outcome != docinfer.OutcomeRefused || inf.Reason != want || inf.Held {
				t.Errorf("extraction %+v, want refused for %q", inf, want)
			}
			if h := heldExtraction(t, cfg.Cache, pipelinetest.PlainText); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Refused: want}) {
				t.Errorf("held %+v, want the refusal", h)
			}
			pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Refused: 1, Requests: 1}, docinfer.Usage{})
		})
	}
}

func TestRunExtractionPermanent(t *testing.T) {
	for _, status := range []int{401, 403, 404, 405, 409, 418, 451, 501, 505} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d final=%t", status, final), func(t *testing.T) {
				e := aitest.Serve(t, aitest.Routes{
					ChatCompletions: extractRoute(t, pipelinetest.PlainText, aitest.ErrorReply{Status: status, Message: "no"}),
					Embeddings:      pipelinetest.EmbedAll,
				})
				cfg := pipelinetest.ExtractConfig(t, e, nil)
				o := runText(t, extractPipeline(t, cfg), pipelinetest.Extracting(final))
				if apiErr, ok := errors.AsType[*ai.APIError](o.Err); !ok || apiErr.Status != status {
					t.Fatalf("Run: %v, want the %d *ai.APIError", o.Err, status)
				}
				if !docinfer.Permanent(o.Err) {
					t.Errorf("Permanent(%v) is false", o.Err)
				}
				extractStopped(t, o, e, cfg.Cache)
			})
		}
	}
	for _, final := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsupported final=%t", final), func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
			client, err := ai.New(e.URL(), http.DefaultClient, completions.New(completions.Options{
				RefusedEfforts: []protocol.ReasoningEffort{protocol.ReasoningEffortLow},
			}), ai.Options{})
			if err != nil {
				t.Fatal(err)
			}
			cfg := pipelinetest.ExtractConfig(t, e, func(c *docinfer.Config) { c.Extraction.Client = client })
			o := runText(t, extractPipeline(t, cfg), pipelinetest.Extracting(final))
			if !docinfer.Permanent(o.Err) {
				t.Errorf("Run: %v, want a permanent error", o.Err)
			}
			if n := pipelinetest.ChatRequests(e); n != 0 {
				t.Errorf("%d extraction requests, want none sent", n)
			}
			extractStopped(t, o, e, cfg.Cache)
		})
	}
}

func TestRunExtractionTransient(t *testing.T) {
	for _, status := range []int{408, 429, 502, 503, 504, 507, 599} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d final=%t", status, final), func(t *testing.T) {
				e := aitest.Serve(t, aitest.Routes{
					ChatCompletions: extractRoute(t, pipelinetest.PlainText, aitest.ErrorReply{Status: status, Message: "later", RetryAfter: "7"}),
					Embeddings:      pipelinetest.EmbedAll,
				})
				cfg := pipelinetest.ExtractConfig(t, e, nil)
				o := runText(t, extractPipeline(t, cfg), pipelinetest.Extracting(final))
				apiErr, ok := errors.AsType[*ai.APIError](o.Err)
				if !ok || apiErr.Status != status {
					t.Fatalf("Run: %v, want the %d *ai.APIError", o.Err, status)
				}
				if apiErr.RetryAfter != 7*time.Second {
					t.Errorf("RetryAfter %v, want 7s", apiErr.RetryAfter)
				}
				if docinfer.Permanent(o.Err) {
					t.Errorf("Permanent(%v) is true", o.Err)
				}
				extractStopped(t, o, e, cfg.Cache)
			})
		}
	}
}

func TestRunExtractionFailed(t *testing.T) {
	cases := []struct {
		name   string
		reply  aitest.Reply
		reason string
	}{
		{"500", aitest.ErrorReply{Status: 500, Message: "broke"}, "500 Internal Server Error: broke"},
		{"stream failed", aitest.RawReply{Frames: []aitest.Frame{
			{Data: `{"error":{"message":"the model broke","type":"server_error"}}`},
		}}, "the model broke"},
		{"undecodable", aitest.RawReply{Frames: []aitest.Frame{{Data: `not JSON`}}}, "completions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{ChatCompletions: extractRoute(t, pipelinetest.PlainText, tc.reply), Embeddings: pipelinetest.EmbedAll})
			cfg := pipelinetest.ExtractConfig(t, e, nil)
			o := runText(t, extractPipeline(t, cfg), pipelinetest.Extracting(false))
			if o.Err == nil || docinfer.Permanent(o.Err) || errors.Is(o.Err, io.ErrUnexpectedEOF) {
				t.Fatalf("Run: %v, want an error neither permanent nor a transport failure", o.Err)
			}
			extractStopped(t, o, e, cfg.Cache)

			cfg = pipelinetest.ExtractConfig(t, e, nil)
			o = runText(t, extractPipeline(t, cfg), pipelinetest.Extracting(true))
			if o.Err != nil {
				t.Fatalf("the final Run: %v, want the job to go on", o.Err)
			}
			inf := oneExtraction(t, o, pipelinetest.ChildPart, pipelinetest.PlainText)
			if inf.Outcome != docinfer.OutcomeFailed || !strings.Contains(inf.Reason, tc.reason) || inf.Held || inf.Text != "" {
				t.Errorf("extraction %+v, want failed, its reason naming %q", inf, tc.reason)
			}
			if h := heldExtraction(t, cfg.Cache, pipelinetest.PlainText); h != nil {
				t.Errorf("a failed extraction was held: %+v", h)
			}
			pipelinetest.CheckExtractionCounts(t, o, docinfer.ExtractionCounts{Failed: 1, Requests: 1}, docinfer.Usage{})
			if o.Counts.Texts != 1 || o.Counts.Embedded == 0 {
				t.Errorf("counts %+v, want the text embedded", o.Counts)
			}
		})
	}
}

func TestRunJoinsExtraction(t *testing.T) {
	gate := &aitest.Gate{}
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: func(ctx context.Context, req aitest.ChatRequest) aitest.Reply {
			pipelinetest.CheckExtractRequest(t, req, pipelinetest.PlainText)
			if err := gate.Wait(ctx); err != nil {
				return aitest.ErrorReply{Status: 503, Message: err.Error()}
			}
			return aitest.ChatReply{Chunks: pipelinetest.ExtractPieces, PromptTokens: 20, CompletionTokens: 9}
		},
		Embeddings: pipelinetest.EmbedAll,
	})
	p := extractPipeline(t, pipelinetest.ExtractConfig(t, e, nil))
	waits := make(chan struct{}, 64)
	docinfer.OnWait(p, func() { waits <- struct{}{} })
	content := dispatch.NewMemoryContent()
	in := pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText)

	batched := make(chan struct{})
	leader := make(chan pipelinetest.Outcome, 1)
	go func() {
		var once sync.Once
		results := func(yield func(docinfer.Result, error) bool) {
			for r, err := range p.Run(t.Context(), content, pipelinetest.Seq(in), pipelinetest.Extracting(false)) {
				if r.Batch != nil {
					once.Do(func() { close(batched) })
				}
				if !yield(r, err) {
					return
				}
			}
		}
		leader <- pipelinetest.Collect(t, results)
	}()
	gate.Await(t, 1)
	pipelinetest.Receive(t, batched, "batch from the leader")
	waiter := startRun(t, p, content, in, pipelinetest.Extracting(false))
	awaitWaiters(t, waits, 1)
	gate.Open()

	lo, wo := pipelinetest.Receive(t, leader, "outcome of the leader"), waiter.outcome(t)
	for _, o := range []pipelinetest.Outcome{lo, wo} {
		if o.Err != nil {
			t.Fatal(o.Err)
		}
	}
	if n := pipelinetest.ChatRequests(e); n != 1 {
		t.Errorf("%d extraction requests, want 1", n)
	}
	if inf := oneExtraction(t, lo, pipelinetest.ChildPart, pipelinetest.PlainText); inf.Held || inf.Text != extractJSON {
		t.Errorf("the leader's extraction %+v, want made", inf)
	}
	if inf := oneExtraction(t, wo, pipelinetest.ChildPart, pipelinetest.PlainText); !inf.Held || inf.Text != extractJSON || inf.Usage != (docinfer.Usage{}) {
		t.Errorf("the waiter's extraction %+v, want held, with no usage", inf)
	}
	if len(wo.Progress) != 0 {
		t.Errorf("the waiter yielded progress %+v", wo.Progress)
	}
	pipelinetest.CheckExtractionCounts(t, lo, docinfer.ExtractionCounts{Extracted: 1, Requests: 1}, docinfer.Usage{Input: 20, Output: 9})
	pipelinetest.CheckExtractionCounts(t, wo, docinfer.ExtractionCounts{Extracted: 1, Held: 1}, docinfer.Usage{})
}
