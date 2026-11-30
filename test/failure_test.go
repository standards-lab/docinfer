package docinfer_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/docproc/dispatch/dispatchtest"
	"github.com/standards-lab/docproc/route"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
	"github.com/standards-lab/go-ai/format"
)

const (
	refusedChunk = "This chunk is refused."
	twoChunks    = refusedChunk + "\n\nThis chunk is embedded."
)

func runTwoChunks(t *testing.T, e *aitest.Endpoint, opts docinfer.Options) (pipelinetest.Outcome, docinfer.Cache) {
	t.Helper()
	cfg := pipelinetest.RunConfig(t, e, nil)
	if pieces, _ := cfg.Chunker.Split(t.Context(), twoChunks); len(pieces) != 2 || pieces[0].Text != refusedChunk {
		t.Fatalf("the fixture cuts into %d chunks, want 2, the first %q", len(pieces), refusedChunk)
	}
	content := dispatch.NewMemoryContent()
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, twoChunks)), opts))
	return o, cfg.Cache
}

func TestRunEmbeddingRefused(t *testing.T) {
	for _, status := range []int{400, 413, 415, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{Embeddings: func(ctx context.Context, req aitest.EmbeddingRequest) aitest.Reply {
				if len(req.Input) > 1 || req.Input[0] == refusedChunk {
					return aitest.ErrorReply{Status: status, Message: "content refused"}
				}
				return pipelinetest.EmbedAll(ctx, req)
			}})
			o, cache := runTwoChunks(t, e, docinfer.Options{})
			if o.Err != nil {
				t.Fatalf("Run: %v", o.Err)
			}
			if n := len(e.Requests()); n != 3 {
				t.Errorf("%d requests, want the call and then each text alone, 3", n)
			}
			wantError := (&ai.APIError{Status: status, Message: "content refused"}).Error()
			for _, c := range o.Chunks() {
				h := held(t, cache, c.Chunk.Digest)
				switch c.Chunk.Text {
				case refusedChunk:
					if c.Chunk.Error != wantError || c.Chunk.Vector != "" {
						t.Errorf("the refused chunk: error %q, vector %q; want error %q", c.Chunk.Error, c.Chunk.Vector, wantError)
					}
					if h == nil || h.Refused != wantError || h.Vector != "" {
						t.Errorf("the refused chunk is held as %+v, want its refusal", h)
					}
				default:
					if c.Chunk.Vector == "" || h == nil || h.Vector != c.Chunk.Vector {
						t.Errorf("the other chunk: vector %q, held %+v", c.Chunk.Vector, h)
					}
				}
			}
			pipelinetest.CheckCounts(t, o, docinfer.Counts{
				Texts: 1, Embedded: 1, Rejected: 1, Requests: 3,
				Tokens: docinfer.Tokens{Embeddings: docinfer.Usage{Input: 3}},
			})
		})
	}
}

func TestRunHeldRefusal(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: func(ctx context.Context, req aitest.EmbeddingRequest) aitest.Reply {
		if slices.Contains(req.Input, refusedChunk) {
			return aitest.ErrorReply{Status: 422, Message: "content refused"}
		}
		return pipelinetest.EmbedAll(ctx, req)
	}})
	cfg := pipelinetest.RunConfig(t, e, nil)
	p := pipelinetest.NewPipeline(t, cfg)
	content := dispatch.NewMemoryContent()
	in := pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, twoChunks)
	if o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{})); o.Err != nil {
		t.Fatal(o.Err)
	}
	requests := len(e.Requests())
	o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{}))
	if o.Err != nil {
		t.Fatal(o.Err)
	}
	if n := len(e.Requests()); n != requests {
		t.Errorf("the second run sent %d requests, want none", n-requests)
	}
	for _, c := range o.Chunks() {
		if c.Chunk.Text == refusedChunk && !strings.Contains(c.Chunk.Error, "content refused") {
			t.Errorf("the held refusal read back as error %q", c.Chunk.Error)
		}
	}
	pipelinetest.CheckCounts(t, o, docinfer.Counts{Texts: 1, Embedded: 1, Rejected: 1, Held: 2})
}

func TestRunEmbeddingPermanent(t *testing.T) {
	for _, status := range []int{401, 403, 404, 405, 409, 418, 451, 501, 505} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d final=%t", status, final), func(t *testing.T) {
				e := aitest.Serve(t, aitest.Routes{Embeddings: func(context.Context, aitest.EmbeddingRequest) aitest.Reply {
					return aitest.ErrorReply{Status: status, Message: "no"}
				}})
				o, cache := runTwoChunks(t, e, docinfer.Options{Final: final})
				apiErr, ok := errors.AsType[*ai.APIError](o.Err)
				if !ok || apiErr.Status != status {
					t.Fatalf("Run: %v, want the %d *ai.APIError", o.Err, status)
				}
				if !docinfer.Permanent(o.Err) {
					t.Errorf("Permanent(%v) is false", o.Err)
				}
				stopped(t, o, e, cache)
			})
		}
	}
}

func TestRunEmbeddingTransient(t *testing.T) {
	for _, status := range []int{408, 429, 502, 503, 504, 507, 599} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d final=%t", status, final), func(t *testing.T) {
				e := aitest.Serve(t, aitest.Routes{Embeddings: func(context.Context, aitest.EmbeddingRequest) aitest.Reply {
					return aitest.ErrorReply{Status: status, Message: "later", RetryAfter: "7"}
				}})
				o, cache := runTwoChunks(t, e, docinfer.Options{Final: final})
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
				stopped(t, o, e, cache)
			})
		}
	}
}

func TestRunEmbeddingTransportFailure(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + l.Addr().String() + "/v1"
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, final := range []bool{false, true} {
		t.Run(fmt.Sprintf("final=%t", final), func(t *testing.T) {
			cfg := pipelinetest.RunConfig(t, aitest.Serve(t, aitest.Routes{}), func(c *docinfer.Config) {
				c.Embeddings.Client = pipelinetest.NewClient(t, closed, ai.TranscribeRoute)
			})
			content := dispatch.NewMemoryContent()
			o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, twoChunks)), docinfer.Options{Final: final}))
			if _, ok := errors.AsType[*url.Error](o.Err); !ok {
				t.Fatalf("Run against a closed port: %v, want a *url.Error", o.Err)
			}
			if docinfer.Permanent(o.Err) {
				t.Errorf("Permanent(%v) is true", o.Err)
			}
			if o.Counts != nil || len(o.Batches) > 0 {
				t.Error("a stopped run yielded batches or counts")
			}
		})
	}
}

func TestRunEmbeddingFailed(t *testing.T) {
	replies := map[string]aitest.Reply{
		"500":         aitest.ErrorReply{Status: http.StatusInternalServerError, Message: "broke"},
		"undecodable": aitest.RawReply{Body: []byte(`{"data":`)},
		"one vector":  aitest.EmbeddingsReply{Vectors: [][]float32{{1, 2}}},
	}
	for name, reply := range replies {
		t.Run(name, func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{Embeddings: func(context.Context, aitest.EmbeddingRequest) aitest.Reply { return reply }})

			o, cache := runTwoChunks(t, e, docinfer.Options{})
			if o.Err == nil || docinfer.Permanent(o.Err) {
				t.Fatalf("Run: %v, want an error not permanent", o.Err)
			}
			stopped(t, o, e, cache)

			o, cache = runTwoChunks(t, e, docinfer.Options{Final: true})
			if o.Err != nil {
				t.Fatalf("the final Run: %v, want the job to go on", o.Err)
			}
			chunks := o.Chunks()
			for _, c := range chunks {
				if c.Chunk.Error == "" || c.Chunk.Vector != "" {
					t.Errorf("chunk %q: error %q, vector %q; want it recorded failed", c.Chunk.Text, c.Chunk.Error, c.Chunk.Vector)
				}
				if h := held(t, cache, c.Chunk.Digest); h != nil {
					t.Errorf("chunk %q failed and was held: %+v", c.Chunk.Text, h)
				}
			}
			pipelinetest.CheckCounts(t, o, docinfer.Counts{Texts: 1, Rejected: 2, Requests: 1})
		})
	}
}

func stopped(t *testing.T, o pipelinetest.Outcome, e *aitest.Endpoint, cache docinfer.Cache) {
	t.Helper()
	if o.Counts != nil || len(o.Batches) > 0 {
		t.Error("a stopped run yielded batches or counts")
	}
	if n := len(e.Requests()); n != 1 {
		t.Errorf("%d requests, want the one call, unsplit", n)
	}
	for _, text := range []string{refusedChunk, "This chunk is embedded."} {
		if h := held(t, cache, pipelinetest.SHA(text)); h != nil {
			t.Errorf("chunk %q held as %+v by a stopped run", text, h)
		}
	}
}

func TestPermanent(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"unsupported", fmt.Errorf("wrapped: %w", &format.UnsupportedError{Format: "completions", Feature: "content part"}), true},
		{"mismatched input", fmt.Errorf("dispatch: %w", dispatch.ErrSHA256), true},
		{"input of neither Path nor Reader", dispatchError(t, false, dispatch.Input{}), true},
		{"input of both Path and Reader", dispatchError(t, false, dispatch.Input{Path: "a.txt", Reader: strings.NewReader("text")}), true},
		{"input SHA-256 not lowercase hex", dispatchError(t, false, dispatch.Input{Reader: strings.NewReader("text"), SHA256: strings.Repeat("A", 64)}), true},
		{"resume cursor of no message", dispatchError(t, true, dispatch.Input{Reader: strings.NewReader(twoMessages), Name: "store.txt", After: 99}), true},
		{"refused request", fmt.Errorf("docinfer: %w", docinfer.ErrRequest), true},
		{"image without a media type", noMediaTypeError(t), true},
		{"window of another media type", windowDefectError(t), true},
		{"refused status", &ai.APIError{Status: 422}, false},
		{"transient status", &ai.APIError{Status: 503}, false},
		{"failed status", &ai.APIError{Status: 500}, false},
		{"transport failure", &url.Error{Op: "Post", URL: "http://localhost", Err: errors.New("refused")}, false},
		{"missing content", &docinfer.MissingError{Err: errors.New("gone")}, false},
		{"other", errors.New("other"), false},
		{"nil", nil, false},
	}
	for _, status := range []int{401, 403, 404, 405, 409, 418, 451, 501, 505} {
		cases = append(cases, struct {
			name string
			err  error
			want bool
		}{fmt.Sprint(status), fmt.Errorf("wrapped: %w", &ai.APIError{Status: status}), true})
	}
	for _, tc := range cases {
		if got := docinfer.Permanent(tc.err); got != tc.want {
			t.Errorf("Permanent(%s) = %t, want %t", tc.name, got, tc.want)
		}
	}
}

const twoMessages = "message 1\nmessage 2"

func dispatchError(t *testing.T, prepared bool, in dispatch.Input) error {
	t.Helper()
	d, err := dispatch.New(dispatch.Config{
		Stages:  dispatch.Stages{route.Text: dispatchtest.NewStage(nil)},
		Index:   dispatch.NewMemoryIndex(0),
		Content: dispatch.NewMemoryContent(),
		Dir:     t.TempDir(),
		Puts:    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared {
		for _, err := range d.Dispatch(t.Context(), dispatch.Input{Reader: strings.NewReader(twoMessages), Name: "store.txt"}) {
			if err != nil {
				t.Fatalf("dispatch of the messages: %v", err)
			}
		}
	}
	for _, err := range d.Dispatch(t.Context(), in) {
		if err != nil {
			if !errors.Is(err, dispatch.ErrRequest) {
				t.Fatalf("dispatch of %+v: %v, want an error matching dispatch.ErrRequest", in, err)
			}
			return err
		}
	}
	t.Fatalf("dispatch of %+v ended without an error", in)
	return nil
}
