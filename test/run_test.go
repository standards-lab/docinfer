package docinfer_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
	"github.com/standards-lab/go-ai/format/completions"
)

var embeddingID = docinfer.Identity{Capability: docinfer.CapabilityEmbeddings, Model: pipelinetest.EmbeddingServed}

func encode(v []float32) string {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func held(t *testing.T, cache docinfer.Cache, digest string) *docinfer.Held {
	t.Helper()
	values, err := cache.Get(t.Context(), docinfer.Key(embeddingID, digest))
	if err != nil {
		t.Fatal(err)
	}
	if values[0] == nil {
		return nil
	}
	var h docinfer.Held
	if err := json.Unmarshal(values[0], &h); err != nil {
		t.Fatalf("the held value of chunk %s: %v", digest, err)
	}
	return &h
}

func vector(t *testing.T, s string) []float32 {
	t.Helper()
	v, err := docinfer.DecodeVector(s)
	if err != nil {
		t.Fatalf("DecodeVector(%q): %v", s, err)
	}
	return v
}

func TestRunEmbedsTextMarkdownAndMetadata(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	cfg := pipelinetest.RunConfig(t, e, func(c *docinfer.Config) { c.EmbedBatch = 2 })
	p := pipelinetest.NewPipeline(t, cfg)
	content := dispatch.NewMemoryContent()
	inputs := []docinfer.Input{
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText),
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.MarkdownOutput, pipelinetest.Markdown),
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.ImageOutput, "an image"),
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.AudioOutput, "a window"),
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.RecordOutput, "{}"),
		pipelinetest.MetadataInput(),
	}

	type want struct {
		kind, text string
		part       dispatch.Part
		output     *dispatch.Output
	}
	var wants []want
	for _, in := range []struct {
		kind, text string
		in         docinfer.Input
	}{{"output", pipelinetest.PlainText, inputs[0]}, {"output", pipelinetest.Markdown, inputs[1]}, {"metadata", inputs[5].Metadata, inputs[5]}} {
		pieces, err := cfg.Chunker.Split(t.Context(), in.text)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range pieces {
			wants = append(wants, want{in.kind, c.Text, in.in.Event.Part, in.in.Event.Output})
		}
	}
	if len(wants) < 4 {
		t.Fatalf("the fixture's texts cut into %d chunks; the test needs more than one call's", len(wants))
	}

	o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
	if o.Err != nil {
		t.Fatalf("Run: %v", o.Err)
	}
	got := o.Chunks()
	if len(got) != len(wants) {
		t.Fatalf("Run yielded %d chunks, want %d", len(got), len(wants))
	}
	for _, w := range wants {
		i := slices.IndexFunc(got, func(g pipelinetest.Placed) bool { return g.Chunk.Text == w.text && g.Source.Kind == w.kind })
		if i < 0 {
			t.Errorf("no %s chunk %q", w.kind, w.text)
			continue
		}
		g := got[i]
		if g.Chunk.Digest != pipelinetest.SHA(w.text) {
			t.Errorf("chunk %q: digest %s, want its text's SHA-256", w.text, g.Chunk.Digest)
		}
		if v := vector(t, g.Chunk.Vector); !slices.Equal(v, pipelinetest.VectorOf(w.text)) {
			t.Errorf("chunk %q: vector %v, want %v", w.text, v, pipelinetest.VectorOf(w.text))
		}
		if g.Part.ID != w.part.ID {
			t.Errorf("chunk %q: part %s, want %s", w.text, g.Part.ID, w.part.ID)
		}
		switch w.kind {
		case "output":
			if g.Source.Output == nil || g.Source.Output.SHA256 != w.output.SHA256 {
				t.Errorf("chunk %q: source output %+v, want %+v", w.text, g.Source.Output, w.output)
			}
			if g.Source.SHA256 != "" {
				t.Errorf("chunk %q: an output's source SHA256 %q, want it held in Output.SHA256 alone", w.text, g.Source.SHA256)
			}
			if g.Source.Stage == nil || *g.Source.Stage != pipelinetest.TextStage {
				t.Errorf("chunk %q: source stage %v, want %v", w.text, g.Source.Stage, pipelinetest.TextStage)
			}
		case "metadata":
			if g.Source.SHA256 != pipelinetest.SHA(inputs[5].Metadata) || g.Source.Output != nil {
				t.Errorf("chunk %q: metadata source %+v, want the metadata text's SHA-256 and no output", w.text, g.Source)
			}
		}
		if h := held(t, cfg.Cache, g.Chunk.Digest); h == nil || h.Vector != g.Chunk.Vector {
			t.Errorf("chunk %q: held %+v, want its vector", w.text, h)
		}
	}
	for _, b := range o.Batches {
		checkBatch(t, b)
	}

	var texts, tokens int
	for _, req := range e.Requests() {
		var body struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.Unmarshal(req.Body, &body); err != nil {
			t.Fatal(err)
		}
		if body.Model != pipelinetest.EmbeddingModel || len(body.Input) > cfg.EmbedBatch {
			t.Errorf("a request of model %q and %d texts, want %q and at most EmbedBatch %d", body.Model, len(body.Input), pipelinetest.EmbeddingModel, cfg.EmbedBatch)
		}
		texts += len(body.Input)
		tokens += 3 * len(body.Input)
	}
	if texts != len(wants) {
		t.Errorf("the endpoint was asked %d texts, want each chunk's once, %d", texts, len(wants))
	}
	want1 := docinfer.Counts{
		Texts: 2, Metadata: 1, Embedded: len(wants), Requests: len(e.Requests()), Images: 1, Windows: 1,
		Tokens: docinfer.Tokens{Embeddings: docinfer.Usage{Input: tokens}},
	}
	pipelinetest.CheckCounts(t, o, want1)

	requests := len(e.Requests())
	o = pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
	if o.Err != nil {
		t.Fatalf("the second Run: %v", o.Err)
	}
	if n := len(e.Requests()); n != requests {
		t.Errorf("the second run sent %d requests, want none", n-requests)
	}
	pipelinetest.CheckCounts(t, o, docinfer.Counts{Texts: 2, Metadata: 1, Embedded: len(wants), Held: len(wants), Images: 1, Windows: 1})
}

func checkBatch(t *testing.T, b docinfer.Batch) {
	t.Helper()
	parts := map[string]bool{}
	for _, p := range b.Parts {
		if parts[p.ID] {
			t.Errorf("a batch holds part %s twice", p.ID)
		}
		parts[p.ID] = true
	}
	sources := map[string]bool{}
	for _, s := range b.Sources {
		if s.Part < 0 || s.Part >= len(b.Parts) {
			t.Fatalf("a source's part index %d is outside the batch's %d parts", s.Part, len(b.Parts))
		}
		j, _ := json.Marshal(s)
		if sources[string(j)] {
			t.Errorf("a batch holds source %s twice", j)
		}
		sources[string(j)] = true
	}
	for _, c := range b.Chunks {
		if c.Source < 0 || c.Source >= len(b.Sources) {
			t.Fatalf("a chunk's source index %d is outside the batch's %d sources", c.Source, len(b.Sources))
		}
	}
	same := docinfer.Batch{Chunks: b.Chunks}
	if b.Digest() != same.Digest() {
		t.Error("a batch's Digest depends on more than its chunks")
	}
	other := docinfer.Batch{Chunks: slices.Clone(b.Chunks)}
	other.Chunks[0].Digest += "0"
	if b.Digest() == other.Digest() {
		t.Error("a batch's Digest doesn't change with its chunks' digests")
	}
}

func TestMetadataText(t *testing.T) {
	p := dispatch.Part{ID: "/", Name: "notes.txt", Size: 12, SHA256: strings.Repeat("c", 64)}
	p.ContentType.Kind, p.ContentType.Route = "text", "text"
	p.ContentType.Stored = "text/plain"
	want := "file name: notes.txt\nsize: 12 bytes\nkind: text\nroute: text\nstored MIME type: text/plain\n"
	if got := docinfer.MetadataText(p); got != want {
		t.Errorf("MetadataText\n got %q\nwant %q", got, want)
	}
}

func TestRunHoldsBeforeItYields(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	cfg := pipelinetest.RunConfig(t, e, func(c *docinfer.Config) { c.EmbedBatch = 1 })
	p := pipelinetest.NewPipeline(t, cfg)
	content := dispatch.NewMemoryContent()
	in := pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText)
	batches := 0
	for r, err := range p.Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{}) {
		if err != nil {
			t.Fatal(err)
		}
		if r.Batch == nil {
			continue
		}
		batches++
		for _, c := range r.Batch.Chunks {
			if h := held(t, cfg.Cache, c.Digest); h == nil || h.Vector != c.Vector {
				t.Errorf("at its batch's yield, chunk %q is held as %+v, want its vector", c.Text, h)
			}
		}
	}
	if batches < 2 {
		t.Errorf("%d batches, want one per call, at least 2", batches)
	}
}

func TestRunPullsWithinPending(t *testing.T) {
	const pending, total = 2, 5
	gate := &aitest.Gate{}
	e := aitest.Serve(t, aitest.Routes{Embeddings: func(ctx context.Context, req aitest.EmbeddingRequest) aitest.Reply {
		if err := gate.Wait(ctx); err != nil {
			return aitest.ErrorReply{Status: 503, Message: err.Error()}
		}
		return pipelinetest.EmbedAll(ctx, req)
	}})
	p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, func(c *docinfer.Config) {
		c.Pending = pending
		c.Bounds = pipelinetest.NewBounds(t, 1, 1, 1, total)
	}))
	content := dispatch.NewMemoryContent()
	var inputs []docinfer.Input
	for i := range total {
		inputs = append(inputs, pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, fmt.Sprintf("Text number %d.", i)))
	}

	var pulled, finished, overrun atomic.Int64
	stream := func(yield func(docinfer.Input, error) bool) {
		for _, in := range inputs {
			if pulled.Add(1) > finished.Load()+pending {
				overrun.Add(1)
			}
			if !yield(in, nil) {
				return
			}
		}
	}
	done := make(chan pipelinetest.Outcome, 1)
	go func() {
		var o pipelinetest.Outcome
		for r, err := range p.Run(t.Context(), content, stream, docinfer.Options{}) {
			switch {
			case err != nil:
				o.Err = err
			case r.Batch != nil:
				finished.Add(1)
				o.Batches = append(o.Batches, *r.Batch)
			case r.Done != nil:
				o.Counts = r.Done
			}
		}
		done <- o
	}()
	for i := range total {
		want := min(pending, total-i)
		gate.Await(t, want)
		if parked := gate.Parked(); parked != want {
			t.Fatalf("after %d inputs finished, %d requests parked, want %d", i, parked, want)
		}
		if n := pulled.Load(); n != int64(i+want) {
			t.Fatalf("after %d inputs finished, %d pulled, want %d", i, n, i+want)
		}
		gate.Release(1)
	}
	o := pipelinetest.Receive(t, done, "outcome of the run")
	if o.Err != nil {
		t.Fatalf("Run: %v", o.Err)
	}
	if n := overrun.Load(); n != 0 {
		t.Errorf("%d inputs pulled with Pending inputs unfinished", n)
	}
	if o.Counts == nil || o.Counts.Embedded != total {
		t.Errorf("counts %+v, want %d embedded", o.Counts, total)
	}
}

func TestRunBatchBytes(t *testing.T) {
	text := "Alpha alpha alpha.\n\nBravo bravo bravo.\n\nCharlie charlie.\n\nDelta delta delta."
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	run := func(batchBytes int) pipelinetest.Outcome {
		t.Helper()
		p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, func(c *docinfer.Config) {
			c.Chunker.Bound = 20
			c.BatchBytes = batchBytes
		}))
		content := dispatch.NewMemoryContent()
		o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, text)), docinfer.Options{}))
		if o.Err != nil {
			t.Fatalf("Run with BatchBytes %d: %v", batchBytes, o.Err)
		}
		return o
	}
	whole := run(1 << 20)
	if len(whole.Batches) != 1 || len(whole.Batches[0].Chunks) < 3 {
		t.Fatalf("the uncapped run yielded %d batches, want one of at least 3 chunks", len(whole.Batches))
	}
	all := whole.Batches[0]
	size := func(n int) int {
		b, err := json.Marshal(docinfer.Batch{Parts: all.Parts, Sources: all.Sources, Chunks: all.Chunks[:n]})
		if err != nil {
			t.Fatal(err)
		}
		return len(b)
	}
	cases := []struct {
		name       string
		batchBytes int
		first      int
	}{
		{"exactly two chunks", size(2), 2},
		{"a byte below two chunks", size(2) - 1, 1},
		{"each chunk alone past the cap", 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := run(tc.batchBytes)
			if n := len(o.Batches[0].Chunks); n != tc.first {
				t.Errorf("the first batch holds %d chunks, want %d", n, tc.first)
			}
			var chunks []docinfer.Chunk
			for i, b := range o.Batches {
				j, err := json.Marshal(b)
				if err != nil {
					t.Fatal(err)
				}
				if len(b.Chunks) > 1 && len(j) > tc.batchBytes {
					t.Errorf("batch %d of %d chunks marshals to %d bytes, past the cap %d", i, len(b.Chunks), len(j), tc.batchBytes)
				}
				if i+1 < len(o.Batches) {
					next := docinfer.Batch{Parts: b.Parts, Sources: b.Sources, Chunks: append(slices.Clone(b.Chunks), o.Batches[i+1].Chunks[0])}
					if k, _ := json.Marshal(next); len(k) <= tc.batchBytes {
						t.Errorf("batch %d was yielded though the next chunk fit under the cap", i)
					}
				}
				checkBatch(t, b)
				for _, c := range b.Chunks {
					c.Source = 0
					chunks = append(chunks, c)
				}
			}
			if !slices.EqualFunc(chunks, all.Chunks, func(a, b docinfer.Chunk) bool { return a == b }) {
				t.Error("the capped batches' chunks aren't the uncapped batch's, in order")
			}
		})
	}
}

func TestRunCancelled(t *testing.T) {
	gate := &aitest.Gate{}
	e := aitest.Serve(t, aitest.Routes{Embeddings: func(ctx context.Context, req aitest.EmbeddingRequest) aitest.Reply {
		if err := gate.Wait(ctx); err != nil {
			return aitest.ErrorReply{Status: 503, Message: err.Error()}
		}
		return pipelinetest.EmbedAll(ctx, req)
	}})
	p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, nil))
	content := dispatch.NewMemoryContent()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan []error, 1)
	go func() {
		var errs []error
		first := true
		for r, err := range p.Run(ctx, content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText)), docinfer.Options{}) {
			if first && r.Input != nil && err == nil {
				first = false
				continue
			}
			if r != (docinfer.Result{}) {
				errs = append(errs, fmt.Errorf("a result %+v", r))
			}
			errs = append(errs, err)
		}
		done <- errs
	}()
	gate.Await(t, 1)
	cancel()
	errs := pipelinetest.Receive(t, done, "end of the cancelled run")
	if len(errs) != 1 || errs[0] != context.Canceled {
		t.Errorf("a cancelled run yielded %v, want context.Canceled alone", errs)
	}
}

type routeBoundTransport struct {
	routeDone <-chan struct{}
	late      *atomic.Bool
}

func (rt routeBoundTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if req.Context().Err() == nil {
		return resp, err
	}
	select {
	case <-rt.routeDone:
	case <-time.After(pipelinetest.Failsafe):
		rt.late.Store(true)
	}
	return resp, err
}

func TestRunWaitsForRequestsInFlight(t *testing.T) {
	const quick, parked = "A text embedded at once.", "A text whose request parks."
	for _, cancelled := range []bool{false, true} {
		name := "stopped ranging"
		if cancelled {
			name = "cancelled"
		}
		t.Run(name, func(t *testing.T) {
			gate := &aitest.Gate{}
			routeDone := make(chan struct{})
			e := aitest.Serve(t, aitest.Routes{Embeddings: func(ctx context.Context, req aitest.EmbeddingRequest) aitest.Reply {
				if !slices.Contains(req.Input, parked) {
					return pipelinetest.EmbedAll(ctx, req)
				}
				defer close(routeDone)
				if err := gate.Wait(ctx); err != nil {
					for range 1000 {
						runtime.Gosched()
					}
					return aitest.ErrorReply{Status: 503, Message: err.Error()}
				}
				return pipelinetest.EmbedAll(ctx, req)
			}})
			var late atomic.Bool
			client, err := ai.New(e.URL(), &http.Client{Transport: routeBoundTransport{routeDone, &late}},
				completions.New(completions.Options{}), ai.Options{})
			if err != nil {
				t.Fatal(err)
			}
			p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, func(c *docinfer.Config) { c.Embeddings.Client = client }))
			content := dispatch.NewMemoryContent()
			inputs := pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, quick),
				pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, parked))
			routeReturned := func() bool {
				select {
				case <-routeDone:
					return true
				default:
					return false
				}
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var results []error
			for r, err := range p.Run(ctx, content, inputs, docinfer.Options{}) {
				if r.Input != nil {
					continue
				}
				results = append(results, err)
				if err != nil {
					if !routeReturned() {
						t.Error("Run yielded its error with its request in flight, its route function not yet returned")
					}
					continue
				}
				if r.Batch == nil || len(r.Batch.Chunks) != 1 || r.Batch.Chunks[0].Text != quick {
					t.Fatalf("Run yielded %+v, want the quick text's batch", r)
				}
				gate.Await(t, 1)
				if !cancelled {
					break
				}
				cancel()
			}
			if !routeReturned() {
				t.Error("Run returned with its request in flight, its route function not yet returned")
			}
			if late.Load() {
				t.Errorf("the parked request's route didn't return within %v of the job's end", pipelinetest.Failsafe)
			}
			want := []error{nil}
			if cancelled {
				want = append(want, context.Canceled)
			}
			if !slices.EqualFunc(results, want, errors.Is) {
				t.Errorf("Run yielded %v, want %v: the batch, then context.Canceled when cancelled", results, want)
			}
		})
	}
}

func TestRunStoppedEarly(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, func(c *docinfer.Config) { c.EmbedBatch = 1 }))
	content := dispatch.NewMemoryContent()
	for _, err := range p.Run(t.Context(), content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText)), docinfer.Options{}) {
		if err != nil {
			t.Fatal(err)
		}
		break
	}
}

func TestRunMissingContent(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, nil))
	in := pipelinetest.OutputInput(t, nil, pipelinetest.ChildPart, dispatch.TextOutput, "never put")
	o := pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), pipelinetest.Seq(in), docinfer.Options{}))
	missing, ok := errors.AsType[*docinfer.MissingError](o.Err)
	if !ok {
		t.Fatalf("Run over missing content: %v, want a *MissingError", o.Err)
	}
	if !errors.Is(o.Err, fs.ErrNotExist) {
		t.Errorf("%v doesn't match fs.ErrNotExist", o.Err)
	}
	if missing.Event.Part.ID != in.Event.Part.ID || missing.Event.Output != in.Event.Output {
		t.Errorf("the MissingError's event %+v, want the input's", missing.Event)
	}
	if docinfer.Permanent(o.Err) {
		t.Error("Permanent reports a MissingError")
	}
	if o.Counts != nil || len(o.Batches) > 0 {
		t.Error("a stopped run yielded batches or counts")
	}
}

func TestRunReadsHeldValues(t *testing.T) {
	const text = "One short chunk."
	digest := pipelinetest.SHA(text)
	vec := encode([]float32{7, 8})
	run := func(t *testing.T, value string) (pipelinetest.Outcome, *aitest.Endpoint, docinfer.Cache) {
		t.Helper()
		e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
		cfg := pipelinetest.RunConfig(t, e, nil)
		if err := cfg.Cache.Put(t.Context(), docinfer.Key(embeddingID, digest), []byte(value)); err != nil {
			t.Fatal(err)
		}
		content := dispatch.NewMemoryContent()
		o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, text)), docinfer.Options{}))
		if o.Err != nil {
			t.Fatal(o.Err)
		}
		return o, e, cfg.Cache
	}
	embedded := docinfer.Counts{Texts: 1, Embedded: 1, Held: 1}
	for _, tc := range []struct {
		value         string
		vector, error string
		counts        docinfer.Counts
	}{
		{` {"vector":"` + vec + `"} `, vec, "", embedded},
		{`{"vector":"` + vec + `","text":"a","incomplete":"max_output_tokens"}`, vec, "", embedded},
		{`{"refused":"no"}`, "", "no", docinfer.Counts{Texts: 1, Rejected: 1, Held: 1}},
	} {
		t.Run("read "+tc.value, func(t *testing.T) {
			o, e, _ := run(t, tc.value)
			if n := len(e.Requests()); n != 0 {
				t.Errorf("%d requests, want the held value read", n)
			}
			if c := o.Chunks(); len(c) != 1 || c[0].Chunk.Vector != tc.vector || c[0].Chunk.Error != tc.error {
				t.Errorf("chunks %+v, want the held vector %q, error %q", c, tc.vector, tc.error)
			}
			pipelinetest.CheckCounts(t, o, tc.counts)
		})
	}
	for _, value := range []string{
		` `, `null`, `"a cat"`, `[]`, `{`, `{"text":1}`, `{"vector":"` + vec + `"} {}`, `{"vector":"` + vec + `"}x`,
		`{"description":"a cat"}`, `{"vector":"not base64!"}`, `{"vector":"AACA"}`, `{}`, `{"text":"a cat"}`,
	} {
		t.Run("miss "+value, func(t *testing.T) {
			o, e, cache := run(t, value)
			if n := len(e.Requests()); n != 1 {
				t.Errorf("%d requests, want the value asked again", n)
			}
			if h := held(t, cache, digest); h == nil || !slices.Equal(vector(t, h.Vector), pipelinetest.VectorOf(text)) {
				t.Errorf("held %+v, want the model's vector in place of the value", h)
			}
			pipelinetest.CheckCounts(t, o, docinfer.Counts{Texts: 1, Embedded: 1, Requests: 1, Tokens: docinfer.Tokens{Embeddings: docinfer.Usage{Input: 3}}})
		})
	}
}

func TestRunWrongDimensions(t *testing.T) {
	const text = "One short chunk."
	digest := pipelinetest.SHA(text)

	t.Run("made", func(t *testing.T) {
		e := aitest.Serve(t, aitest.Routes{Embeddings: func(_ context.Context, req aitest.EmbeddingRequest) aitest.Reply {
			return aitest.EmbeddingsReply{Vectors: [][]float32{{1, 2, 3}}}
		}})
		cfg := pipelinetest.RunConfig(t, e, nil)
		content := dispatch.NewMemoryContent()
		o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, text)), docinfer.Options{}))
		if o.Err == nil || !docinfer.Permanent(o.Err) {
			t.Fatalf("a made vector of 3 dimensions: %v, want a permanent error", o.Err)
		}
		if h := held(t, cfg.Cache, digest); h != nil {
			t.Errorf("the wrong vector was held: %+v", h)
		}
	})
	t.Run("held", func(t *testing.T) {
		e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
		cfg := pipelinetest.RunConfig(t, e, nil)
		value, _ := json.Marshal(docinfer.Held{Vector: encode([]float32{1, 2, 3})})
		if err := cfg.Cache.Put(t.Context(), docinfer.Key(embeddingID, digest), value); err != nil {
			t.Fatal(err)
		}
		content := dispatch.NewMemoryContent()
		o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, text)), docinfer.Options{}))
		if o.Err == nil || !docinfer.Permanent(o.Err) {
			t.Fatalf("a held vector of 3 dimensions: %v, want a permanent error", o.Err)
		}
		if n := len(e.Requests()); n != 0 {
			t.Errorf("%d requests, want none: the held vector is checked after the Get", n)
		}
	})
}

func TestRunInputStreamError(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, nil))
	broken := errors.New("broken stream")
	stream := func(yield func(docinfer.Input, error) bool) { yield(docinfer.Input{}, broken) }
	o := pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), stream, docinfer.Options{}))
	if !errors.Is(o.Err, broken) || o.Counts != nil {
		t.Errorf("Run over a broken stream: %v, counts %v; want the stream's error alone", o.Err, o.Counts)
	}
}
