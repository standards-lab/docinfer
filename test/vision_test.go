package docinfer_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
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
	"github.com/standards-lab/go-ai/format"
	"github.com/standards-lab/go-ai/format/completions"
	"github.com/standards-lab/go-ai/format/responses"
	"github.com/standards-lab/go-ai/protocol"
)

const (
	refusal = "I can't describe this image."
)

var visionID = docinfer.Vision{
	Model: pipelinetest.VisionModel, Served: pipelinetest.VisionServed, Prompt: pipelinetest.VisionPrompt, MaxTokens: pipelinetest.VisionTokens, Reasoning: protocol.ReasoningEffortLow,
}.Identity()

func chatRoute(t *testing.T, reply aitest.Reply) func(context.Context, aitest.ChatRequest) aitest.Reply {
	return func(_ context.Context, req aitest.ChatRequest) aitest.Reply {
		pipelinetest.CheckVisionRequest(t, req)
		return reply
	}
}

func heldImage(t *testing.T, cache docinfer.Cache) *docinfer.Held {
	t.Helper()
	values, err := cache.Get(t.Context(), docinfer.Key(visionID, pipelinetest.SHA(string(pipelinetest.ImageBytes))))
	if err != nil {
		t.Fatal(err)
	}
	if values[0] == nil {
		return nil
	}
	var h docinfer.Held
	if err := json.Unmarshal(values[0], &h); err != nil {
		t.Fatalf("the held description: %v", err)
	}
	return &h
}

func visionCounts(vc docinfer.VisionCounts, vision docinfer.Usage, embedded, held int) docinfer.Counts {
	c := docinfer.Counts{
		Images: 1, Vision: &vc, Embedded: embedded, Held: held,
		Tokens: docinfer.Tokens{Vision: &vision, Embeddings: docinfer.Usage{Input: 3 * (embedded - held)}},
	}
	if embedded > held {
		c.Requests = 1
	}
	return c
}

func TestRunDescribesImage(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: chatRoute(t, aitest.ChatReply{Text: pipelinetest.Description, PromptTokens: 11, CompletionTokens: 7}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	cfg := pipelinetest.VisionConfig(t, e, nil, nil)
	p := pipelinetest.NewPipeline(t, cfg)
	content := dispatch.NewMemoryContent()
	in := pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType)

	o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{}))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	inf := pipelinetest.OneInference(t, o)
	if inf.Outcome != docinfer.OutcomeDescribed || inf.Text != pipelinetest.Description || inf.TextSHA256 != pipelinetest.SHA(pipelinetest.Description) ||
		inf.Reason != "" || inf.Held || inf.Usage != (docinfer.Usage{Input: 11, Output: 7}) {
		t.Errorf("inference %+v, want described, its text, and the reply's usage", inf)
	}
	if h := heldImage(t, cfg.Cache); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Text: pipelinetest.Description}) {
		t.Errorf("held %+v, want the description", h)
	}
	pieces, _ := cfg.Chunker.Split(t.Context(), pipelinetest.Description)
	chunks := o.Chunks()
	if len(chunks) != len(pieces) || len(pieces) < 2 {
		t.Fatalf("%d chunks, want the description's %d", len(chunks), len(pieces))
	}
	for i, c := range chunks {
		s := c.Source
		if c.Chunk.Text != pieces[i].Text || c.Chunk.Index != i || c.Chunk.Vector == "" {
			t.Errorf("chunk %d: %+v, want %q embedded", i, c.Chunk, pieces[i].Text)
		}
		if s.Kind != "vision" || s.SHA256 != pipelinetest.SHA(pipelinetest.Description) || s.Incomplete != "" ||
			s.Stage == nil || *s.Stage != pipelinetest.TextStage || s.Output == nil || !reflect.DeepEqual(*s.Output, *in.Event.Output) {
			t.Errorf("chunk %d's source %+v, want kind vision of the description, the image its output", i, s)
		}
		if c.Part.ID != pipelinetest.ChildPart.ID {
			t.Errorf("chunk %d's part %q, want %q", i, c.Part.ID, pipelinetest.ChildPart.ID)
		}
	}
	pipelinetest.CheckCounts(t, o, visionCounts(docinfer.VisionCounts{Described: 1, Requests: 1}, docinfer.Usage{Input: 11, Output: 7}, 2, 0))

	requests := len(e.Requests())
	o = pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), pipelinetest.Seq(in), docinfer.Options{}))
	if o.Err != nil {
		t.Fatalf("the second run, over no content: %v", o.Err)
	}
	if n := len(e.Requests()); n != requests {
		t.Errorf("the second run sent %d requests, want none", n-requests)
	}
	inf = pipelinetest.OneInference(t, o)
	if inf.Outcome != docinfer.OutcomeDescribed || inf.Text != pipelinetest.Description || !inf.Held || inf.Usage != (docinfer.Usage{}) {
		t.Errorf("the held inference %+v, want described, held, with no usage", inf)
	}
	pipelinetest.CheckCounts(t, o, visionCounts(docinfer.VisionCounts{Described: 1, Held: 1}, docinfer.Usage{}, 2, 2))
}

func TestRunImageRefusal(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: chatRoute(t, aitest.ChatReply{Refusal: refusal, PromptTokens: 11, CompletionTokens: 3}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	cfg := pipelinetest.VisionConfig(t, e, nil, nil)
	p := pipelinetest.NewPipeline(t, cfg)
	content := dispatch.NewMemoryContent()
	in := pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType)

	o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{}))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	inf := pipelinetest.OneInference(t, o)
	if inf.Outcome != docinfer.OutcomeRefused || inf.Reason != refusal || inf.Text != "" || inf.TextSHA256 != "" {
		t.Errorf("inference %+v, want refused, its reason the refusal", inf)
	}
	if h := heldImage(t, cfg.Cache); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Refused: refusal}) {
		t.Errorf("held %+v, want the refusal", h)
	}
	if len(o.Batches) > 0 {
		t.Errorf("a refused image yielded %d batches", len(o.Batches))
	}
	pipelinetest.CheckCounts(t, o, visionCounts(docinfer.VisionCounts{Refused: 1, Requests: 1}, docinfer.Usage{Input: 11, Output: 3}, 0, 0))

	o = pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{}))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if inf := pipelinetest.OneInference(t, o); inf.Outcome != docinfer.OutcomeRefused || inf.Reason != refusal || !inf.Held {
		t.Errorf("the held refusal read back as %+v", inf)
	}
	pipelinetest.CheckCounts(t, o, visionCounts(docinfer.VisionCounts{Refused: 1, Held: 1}, docinfer.Usage{}, 0, 0))
}

func TestRunImageIncomplete(t *testing.T) {
	cases := []struct {
		finish, reason, text string
		chunks               int
		counts               docinfer.VisionCounts
	}{
		{"length", "max_output_tokens", pipelinetest.Description, 2, docinfer.VisionCounts{Incomplete: 1, Requests: 1}},
		{"content_filter", "content_filter", "", 0, docinfer.VisionCounts{Incomplete: 1, Empty: 1, Requests: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.finish, func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{
				ChatCompletions: chatRoute(t, aitest.ChatReply{Text: tc.text, Finish: tc.finish, PromptTokens: 11, CompletionTokens: 9}),
				Embeddings:      pipelinetest.EmbedAll,
			})
			cfg := pipelinetest.VisionConfig(t, e, nil, nil)
			content := dispatch.NewMemoryContent()
			o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType)), docinfer.Options{}))
			if o.Err != nil {
				t.Fatal(o.Err)
			}
			inf := pipelinetest.OneInference(t, o)
			if inf.Outcome != docinfer.OutcomeIncomplete || inf.Reason != tc.reason || inf.Text != tc.text {
				t.Errorf("inference %+v, want incomplete for %s, its text kept", inf, tc.reason)
			}
			if h := heldImage(t, cfg.Cache); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Text: tc.text, Incomplete: tc.reason}) {
				t.Errorf("held %+v, want the text and its reason", h)
			}
			chunks := o.Chunks()
			for _, c := range chunks {
				if c.Source.Kind != "vision" || c.Source.Incomplete != tc.reason {
					t.Errorf("chunk source %+v, want kind vision, incomplete for %s", c.Source, tc.reason)
				}
			}
			if len(chunks) != tc.chunks {
				t.Errorf("%d chunks, want %d", len(chunks), tc.chunks)
			}
			pipelinetest.CheckCounts(t, o, visionCounts(tc.counts, docinfer.Usage{Input: 11, Output: 9}, tc.chunks, 0))
		})
	}
}

func TestRunImageWithoutMediaType(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{ChatCompletions: chatRoute(t, aitest.ChatReply{Text: pipelinetest.Description}), Embeddings: pipelinetest.EmbedAll})
	content := dispatch.NewMemoryContent()
	in := pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, "")

	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, pipelinetest.VisionConfig(t, e, nil, nil)).Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{Final: true}))
	if o.Err == nil || !docinfer.Permanent(o.Err) {
		t.Fatalf("Run over an image without a media type: %v, want a permanent error", o.Err)
	}
	if n := len(e.Requests()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}

	o = pipelinetest.Collect(t, pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, nil)).Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{}))
	if o.Err != nil {
		t.Fatalf("Run with vision skipped: %v", o.Err)
	}
	pipelinetest.CheckCounts(t, o, docinfer.Counts{Images: 1})
}

func noMediaTypeError(t *testing.T) error {
	t.Helper()
	e := aitest.Serve(t, aitest.Routes{})
	content := dispatch.NewMemoryContent()
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, pipelinetest.VisionConfig(t, e, nil, nil)).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, "")), docinfer.Options{}))
	if o.Err == nil {
		t.Fatal("Run over an image without a media type yielded no error")
	}
	return o.Err
}

func runImage(t *testing.T, cfg docinfer.Config, opts docinfer.Options) pipelinetest.Outcome {
	t.Helper()
	content := dispatch.NewMemoryContent()
	return pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType)), opts))
}

func imageStopped(t *testing.T, o pipelinetest.Outcome, e *aitest.Endpoint, cache docinfer.Cache) {
	t.Helper()
	if o.Counts != nil || len(o.Batches) > 0 || len(o.Inferences) > 0 {
		t.Error("a stopped run yielded inferences, batches, or counts")
	}
	if n := len(e.Requests()); n > 1 {
		t.Errorf("%d requests, want at most the one", n)
	}
	if h := heldImage(t, cache); h != nil {
		t.Errorf("a stopped run held %+v", h)
	}
}

func TestRunImageRefusedStatus(t *testing.T) {
	for _, status := range []int{400, 413, 415, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{ChatCompletions: chatRoute(t, aitest.ErrorReply{Status: status, Message: "image refused"})})
			cfg := pipelinetest.VisionConfig(t, e, nil, nil)
			o := runImage(t, cfg, docinfer.Options{})
			if o.Err != nil {
				t.Fatalf("Run: %v", o.Err)
			}
			want := (&ai.APIError{Status: status, Message: "image refused"}).Error()
			if inf := pipelinetest.OneInference(t, o); inf.Outcome != docinfer.OutcomeRefused || inf.Reason != want || inf.Held {
				t.Errorf("inference %+v, want refused for %q", inf, want)
			}
			if h := heldImage(t, cfg.Cache); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Refused: want}) {
				t.Errorf("held %+v, want the refusal", h)
			}
			pipelinetest.CheckCounts(t, o, visionCounts(docinfer.VisionCounts{Refused: 1, Requests: 1}, docinfer.Usage{}, 0, 0))
		})
	}
}

func TestRunImagePermanent(t *testing.T) {
	for _, status := range []int{401, 403, 404, 405, 409, 418, 451, 501, 505} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d final=%t", status, final), func(t *testing.T) {
				e := aitest.Serve(t, aitest.Routes{ChatCompletions: chatRoute(t, aitest.ErrorReply{Status: status, Message: "no"})})
				cfg := pipelinetest.VisionConfig(t, e, nil, nil)
				o := runImage(t, cfg, docinfer.Options{Final: final})
				if apiErr, ok := errors.AsType[*ai.APIError](o.Err); !ok || apiErr.Status != status {
					t.Fatalf("Run: %v, want the %d *ai.APIError", o.Err, status)
				}
				if !docinfer.Permanent(o.Err) {
					t.Errorf("Permanent(%v) is false", o.Err)
				}
				imageStopped(t, o, e, cfg.Cache)
			})
		}
	}
	for _, final := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsupported final=%t", final), func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{ChatCompletions: chatRoute(t, aitest.ChatReply{Text: pipelinetest.Description})})
			wireFormat := completions.New(completions.Options{RefusedEfforts: []protocol.ReasoningEffort{protocol.ReasoningEffortLow}})
			cfg := pipelinetest.VisionConfig(t, e, wireFormat, nil)
			o := runImage(t, cfg, docinfer.Options{Final: final})
			if _, ok := errors.AsType[*format.UnsupportedError](o.Err); !ok {
				t.Fatalf("Run: %v, want a *format.UnsupportedError", o.Err)
			}
			if !docinfer.Permanent(o.Err) {
				t.Errorf("Permanent(%v) is false", o.Err)
			}
			if n := len(e.Requests()); n != 0 {
				t.Errorf("%d requests, want none sent", n)
			}
			imageStopped(t, o, e, cfg.Cache)
		})
	}
}

func TestRunImageTransient(t *testing.T) {
	for _, status := range []int{408, 429, 502, 503, 504, 507, 599} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d final=%t", status, final), func(t *testing.T) {
				e := aitest.Serve(t, aitest.Routes{ChatCompletions: chatRoute(t, aitest.ErrorReply{Status: status, Message: "later", RetryAfter: "7"})})
				cfg := pipelinetest.VisionConfig(t, e, nil, nil)
				o := runImage(t, cfg, docinfer.Options{Final: final})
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
				imageStopped(t, o, e, cfg.Cache)
			})
		}
	}
}

func TestRunImageTransportFailure(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + l.Addr().String() + "/v1"
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, final := range []bool{false, true} {
		t.Run(fmt.Sprintf("closed final=%t", final), func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{})
			cfg := pipelinetest.VisionConfig(t, e, nil, func(c *docinfer.Config) {
				c.Vision.Client = pipelinetest.NewClient(t, closed, ai.TranscribeRoute)
			})
			o := runImage(t, cfg, docinfer.Options{Final: final})
			if _, ok := errors.AsType[*url.Error](o.Err); !ok {
				t.Fatalf("Run against a closed port: %v, want a *url.Error", o.Err)
			}
			if docinfer.Permanent(o.Err) {
				t.Errorf("Permanent(%v) is true", o.Err)
			}
			imageStopped(t, o, e, cfg.Cache)
		})
		t.Run(fmt.Sprintf("broken final=%t", final), func(t *testing.T) {
			broken := aitest.RawReply{Header: http.Header{"Content-Length": {"4096"}}, Body: []byte(`{"id":"chatcmpl-1","choices":[`)}
			e := aitest.Serve(t, aitest.Routes{ChatCompletions: chatRoute(t, broken)})
			cfg := pipelinetest.VisionConfig(t, e, nil, nil)
			o := runImage(t, cfg, docinfer.Options{Final: final})
			if o.Err == nil || !strings.Contains(o.Err.Error(), "unexpected EOF") {
				t.Fatalf("Run over a broken reply: %v, want io.ErrUnexpectedEOF", o.Err)
			}
			if docinfer.Permanent(o.Err) {
				t.Errorf("Permanent(%v) is true", o.Err)
			}
			imageStopped(t, o, e, cfg.Cache)
		})
	}
}

func TestRunImageFailed(t *testing.T) {
	failed := []byte(`{"id":"resp-1","object":"response","model":"vision-model","status":"failed",` +
		`"error":{"code":"server_error","message":"the model broke"},"output":[]}`)
	cases := []struct {
		name       string
		routes     aitest.Routes
		wireFormat format.Format
		reason     string
	}{
		{"500", aitest.Routes{ChatCompletions: chatRoute(t, aitest.ErrorReply{Status: 500, Message: "broke"})}, nil, "500 Internal Server Error: broke"},
		{"undecodable", aitest.Routes{ChatCompletions: chatRoute(t, aitest.RawReply{Body: []byte(`not JSON`)})}, nil, "completions"},
		{"status failed", aitest.Routes{Raw: map[string]func(context.Context, aitest.RawRequest) aitest.Reply{
			"responses": func(context.Context, aitest.RawRequest) aitest.Reply { return aitest.RawReply{Body: failed} },
		}}, responses.New(responses.Options{}), "the model broke"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.routes.Embeddings = pipelinetest.EmbedAll
			e := aitest.Serve(t, tc.routes)
			cfg := pipelinetest.VisionConfig(t, e, tc.wireFormat, nil)
			o := runImage(t, cfg, docinfer.Options{})
			if o.Err == nil || docinfer.Permanent(o.Err) {
				t.Fatalf("Run: %v, want an error not permanent", o.Err)
			}
			imageStopped(t, o, e, cfg.Cache)

			cfg = pipelinetest.VisionConfig(t, e, tc.wireFormat, nil)
			content := dispatch.NewMemoryContent()
			inputs := pipelinetest.Seq(pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType), pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText))
			o = pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, inputs, docinfer.Options{Final: true}))
			if o.Err != nil {
				t.Fatalf("the final Run: %v, want the job to go on", o.Err)
			}
			inf := pipelinetest.OneInference(t, o)
			if inf.Outcome != docinfer.OutcomeFailed || !strings.Contains(inf.Reason, tc.reason) || inf.Held || inf.Text != "" {
				t.Errorf("inference %+v, want failed, its reason naming %q", inf, tc.reason)
			}
			if h := heldImage(t, cfg.Cache); h != nil {
				t.Errorf("a failed image was held: %+v", h)
			}
			if o.Counts == nil || o.Counts.Texts != 1 || o.Counts.Embedded == 0 ||
				*o.Counts.Vision != (docinfer.VisionCounts{Failed: 1, Requests: 1}) {
				t.Errorf("counts %+v, want the image failed and the text embedded", o.Counts)
			}
		})
	}
}

func TestRunKeysByServedModel(t *testing.T) {
	var models []string
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: func(_ context.Context, req aitest.ChatRequest) aitest.Reply {
			models = append(models, req.Model)
			return aitest.ChatReply{Text: pipelinetest.Description}
		},
		Embeddings: pipelinetest.EmbedAll,
	})
	cache := docinfer.NewMemoryCache()
	content := dispatch.NewMemoryContent()
	in := pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType)
	run := func(model, served string) docinfer.VisionCounts {
		t.Helper()
		cfg := pipelinetest.VisionConfig(t, e, nil, func(c *docinfer.Config) {
			c.Vision.Model, c.Vision.Served = model, served
			c.Cache = cache
		})
		o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{}))
		if o.Err != nil {
			t.Fatal(o.Err)
		}
		return *o.Counts.Vision
	}
	for _, tc := range []struct {
		name, model, served string
		want                docinfer.VisionCounts
		sent                []string
	}{
		{"first", pipelinetest.VisionModel, pipelinetest.VisionServed, docinfer.VisionCounts{Described: 1, Requests: 1}, []string{pipelinetest.VisionModel}},
		{"another model served under the alias", pipelinetest.VisionModel, "org/vision-2", docinfer.VisionCounts{Described: 1, Requests: 1}, []string{pipelinetest.VisionModel, pipelinetest.VisionModel}},
		{"the model served under another alias", "another-alias", pipelinetest.VisionServed, docinfer.VisionCounts{Described: 1, Held: 1}, []string{pipelinetest.VisionModel, pipelinetest.VisionModel}},
	} {
		if got := run(tc.model, tc.served); got != tc.want {
			t.Errorf("%s: vision counts %+v, want %+v", tc.name, got, tc.want)
		}
		if !slices.Equal(models, tc.sent) {
			t.Errorf("%s: requests named %q, want %q", tc.name, models, tc.sent)
		}
	}
	if h := heldImage(t, cache); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Text: pipelinetest.Description}) {
		t.Errorf("held under the served model %+v, want the description", h)
	}
}

func TestRunEchoesOrigin(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: chatRoute(t, aitest.ChatReply{Text: pipelinetest.Description, PromptTokens: 11, CompletionTokens: 7}),
		Embeddings:      pipelinetest.EmbedAll,
	})
	p := pipelinetest.NewPipeline(t, pipelinetest.VisionConfig(t, e, nil, nil))
	content := dispatch.NewMemoryContent()
	meta, text, image := pipelinetest.MetadataInput(), pipelinetest.OutputInput(t, content, pipelinetest.InputPart, dispatch.TextOutput, pipelinetest.PlainText), pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType)
	meta.Origin, text.Origin, image.Origin = "a.docx", "a.docx", "b.png"

	o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(meta, text, image), docinfer.Options{}))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if inf := pipelinetest.OneInference(t, o); inf.Origin != "b.png" {
		t.Errorf("the image's inference of origin %q, want b.png", inf.Origin)
	}
	want := map[string]string{"metadata": "a.docx", "output": "a.docx", "vision": "b.png"}
	kinds := map[string]bool{}
	for _, c := range o.Chunks() {
		kinds[c.Source.Kind] = true
		if c.Source.Origin != want[c.Source.Kind] {
			t.Errorf("a chunk of a %s source of origin %q, want %q", c.Source.Kind, c.Source.Origin, want[c.Source.Kind])
		}
	}
	if len(kinds) != len(want) {
		t.Errorf("chunks of sources %v, want one of each of %v", kinds, want)
	}
}
