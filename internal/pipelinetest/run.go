package pipelinetest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/chunk"
	"github.com/standards-lab/docinfer/join"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
)

// EmbeddingModel, EmbeddingServed, and Dimensions are the embedding model every test pipeline
// requests, the name the endpoint serves it under, and its vectors' dimensions.
const (
	EmbeddingModel  = "embedding-model"
	EmbeddingServed = "org/embedding-1"
	Dimensions      = 2
)

// VectorOf returns the vector the test endpoint embeds text as: its length and its count of spaces.
func VectorOf(text string) []float32 {
	return []float32{float32(len(text)), float32(strings.Count(text, " "))}
}

// Runes counts text's tokens as its runes, as a [chunk.Splitter]'s Count.
func Runes(_ context.Context, text string) (int, error) { return utf8.RuneCountInString(text), nil }

// EmbedAll replies to an embeddings request with each input's [VectorOf], at 3 prompt tokens an input.
func EmbedAll(_ context.Context, req aitest.EmbeddingRequest) aitest.Reply {
	vectors := make([][]float32, len(req.Input))
	for i, text := range req.Input {
		vectors[i] = VectorOf(text)
	}
	return aitest.EmbeddingsReply{Vectors: vectors, PromptTokens: 3 * len(req.Input)}
}

// RunConfig returns a pipeline configuration over e that embeds alone, with edit, when it isn't nil,
// applied to it.
func RunConfig(t *testing.T, e *aitest.Endpoint, edit func(*docinfer.Config)) docinfer.Config {
	t.Helper()
	cfg := docinfer.Config{
		Embeddings: docinfer.Embeddings{Client: NewClient(t, e.URL(), ai.TranscribeRoute), Model: EmbeddingModel, Served: EmbeddingServed},
		Chunker:    chunk.Splitter{Bound: 40, Runes: 1 << 20, Count: Runes, Model: EmbeddingServed},
		Dimensions: Dimensions,
		Cache:      docinfer.NewMemoryCache(),
		Bounds:     NewBounds(t, 1, 1, 1, 4),
		Pending:    4,
		EmbedBatch: 8,
		BatchBytes: 1 << 20,
		Join:       join.Request{WordsPerSecond: 3},
	}
	if edit != nil {
		edit(&cfg)
	}
	return cfg
}

// Failsafe bounds every wait for something that should happen.
const Failsafe = 10 * time.Second

// Receive returns the next value from ch, failing t if none arrives within [Failsafe]; what names
// the value in the failure.
func Receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	var v T
	select {
	case v = <-ch:
	case <-time.After(Failsafe):
		t.Fatalf("no %s within %v", what, Failsafe)
	}
	return v
}

// NewPipeline returns the pipeline [docinfer.New] makes of cfg, failing t on its error.
func NewPipeline(t *testing.T, cfg docinfer.Config) *docinfer.Pipeline {
	t.Helper()
	p, err := docinfer.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// InputPart is a run's input, a document; ChildPart, a part inside it; and TextStage, the stage
// that outputs their text.
var (
	InputPart = dispatch.Part{ID: "/", Name: "report.docx", Size: 2048, SHA256: strings.Repeat("a", 64)}
	ChildPart = dispatch.Part{ID: "/word%2Fmedia%2Fpage", Name: "page", Size: 512, SHA256: strings.Repeat("b", 64),
		Parent: "/", Depth: 1, Where: "word/media/page"}
	TextStage = dispatch.Identity{Name: "office", Version: "1", Config: "c0"}
)

// OutputInput returns the input of ChildPart's or another part's output of kind holding text, put
// into content when content isn't nil.
func OutputInput(t *testing.T, content *dispatch.MemoryContent, part dispatch.Part, kind dispatch.OutputKind, text string) docinfer.Input {
	t.Helper()
	sha := SHA(text)
	if content != nil {
		if err := content.Put(t.Context(), sha, strings.NewReader(text)); err != nil {
			t.Fatal(err)
		}
	}
	return docinfer.Input{Event: dispatch.Event{
		Part:   part,
		Stage:  TextStage,
		Output: &dispatch.Output{Kind: kind, Name: string(kind), MediaType: "text/plain", SHA256: sha},
	}}
}

// MetadataInput returns the input of [InputPart]'s metadata.
func MetadataInput() docinfer.Input {
	return docinfer.Input{Event: dispatch.Event{Part: InputPart, Outcome: dispatch.Prepared}, Metadata: docinfer.MetadataText(InputPart)}
}

// Seq yields inputs in order, with no error.
func Seq(inputs ...docinfer.Input) iter.Seq2[docinfer.Input, error] {
	return func(yield func(docinfer.Input, error) bool) {
		for _, in := range inputs {
			if !yield(in, nil) {
				return
			}
		}
	}
}

// Outcome is what a run yielded, gathered by [Collect]: each kind of result in order, the counts
// or the error that ended it, whether anything came after them, the number of results, and all of
// them in order.
type Outcome struct {
	Inputs     []docinfer.Input
	Inferences []docinfer.Inference
	Progress   []docinfer.Progress
	Batches    []docinfer.Batch
	Settled    []int
	Counts     *docinfer.Counts
	Err        error
	after      bool
	Results    int
	All        []docinfer.Result
}

// Collect gathers a run's results into an [Outcome], failing t where their order breaks the run's
// contract: a result before the echo of the input it derives from, after the settlement of every
// input it may derive from, or after the counts or the error, and an input unsettled at the counts.
func Collect(t *testing.T, results iter.Seq2[docinfer.Result, error]) Outcome {
	t.Helper()
	var o Outcome
	from := Derivation{}
	unechoed := func(what, sha string) {
		if len(from.bySHA[sha]) == 0 {
			t.Errorf("%s %s before the echo of the input it derives from", what, sha)
		}
	}
	settled := map[int]bool{}
	settledFrom := func(what string, positions []int) {
		if len(positions) > 0 && !slices.ContainsFunc(positions, func(p int) bool { return !settled[p] }) {
			t.Errorf("%s after the settlement of every input it may derive from, %v", what, positions)
		}
	}
	allSettled := func() bool {
		return len(o.Inputs) > 0 && len(settled) == len(o.Inputs)
	}
	var loose []string
	for r, err := range results {
		o.Results++
		if o.Counts != nil || o.Err != nil {
			o.after = true
		}
		scoped := r.Inference != nil && r.Inference.Scope == docinfer.ScopeDocument
		timelined := r.Inference != nil && r.Inference.Scope == docinfer.ScopeTimeline
		documentPhase := scoped || (r.Progress != nil && allSettled())
		if scoped && !allSettled() {
			t.Errorf("the %s inference before every input settled", r.Inference.Scope)
		}
		if err == nil {
			o.All = append(o.All, r)
			if r.Input != nil {
				from.Echo(len(o.Inputs), *r.Input)
			} else if what, positions := from.Derived(r); positions != nil && !documentPhase && !timelined {
				settledFrom(what, positions)
			}
		}
		switch {
		case err != nil:
			if r != (docinfer.Result{}) {
				t.Errorf("a result beside the error %v", err)
			}
			o.Err = err
		case r.Input != nil:
			o.Inputs = append(o.Inputs, *r.Input)
		case r.Inference != nil:
			if scoped || timelined {
				if timelined {
					loose = nil
				}
				o.Inferences = append(o.Inferences, *r.Inference)
				break
			}
			if r.Inference.Capability == docinfer.CapabilityExtraction {
				unechoed("extraction of", r.Inference.ContentSHA256[0])
			} else {
				for _, c := range r.Inference.ContentSHA256 {
					if c != "" {
						unechoed("inference of", c)
					}
				}
			}
			o.Inferences = append(o.Inferences, *r.Inference)
		case r.Progress != nil && documentPhase:
			if slices.ContainsFunc(o.Inferences, func(inf docinfer.Inference) bool { return inf.Scope == docinfer.ScopeDocument }) {
				t.Errorf("progress of text %s after the document's inference", r.Progress.ContentSHA256)
			}
			o.Progress = append(o.Progress, *r.Progress)
		case r.Progress != nil && len(from.bySHA[r.Progress.ContentSHA256]) == 0:
			loose = append(loose, r.Progress.ContentSHA256)
			o.Progress = append(o.Progress, *r.Progress)
		case r.Progress != nil:
			unechoed("progress of", r.Progress.ContentSHA256)
			if slices.ContainsFunc(o.Inferences, func(inf docinfer.Inference) bool {
				return inf.Capability == docinfer.CapabilityExtraction && slices.Equal(inf.ContentSHA256, []string{r.Progress.ContentSHA256})
			}) {
				t.Errorf("progress of text %s after its extraction's inference", r.Progress.ContentSHA256)
			}
			o.Progress = append(o.Progress, *r.Progress)
		case r.Batch != nil:
			for _, s := range r.Batch.Sources {
				switch {
				case s.Kind == "metadata" && s.Output == nil:
					unechoed("a batch of metadata", s.SHA256)
				case s.Output != nil:
					unechoed("a batch of "+s.Kind, s.Output.SHA256)
				}
				if s.Kind == "vision" && !slices.ContainsFunc(o.Inferences, func(inf docinfer.Inference) bool {
					return slices.Equal(inf.ContentSHA256, []string{s.Output.SHA256})
				}) {
					t.Errorf("a batch holds chunks of image %s before its inference", s.Output.SHA256)
				}
			}
			o.Batches = append(o.Batches, *r.Batch)
		case r.Settled != nil:
			p := *r.Settled
			switch {
			case p < 0 || p >= len(o.Inputs):
				t.Errorf("settlement of input %d, of %d echoed", p, len(o.Inputs))
			case settled[p]:
				t.Errorf("input %d settled twice", p)
			}
			settled[p] = true
			o.Settled = append(o.Settled, p)
		case r.Done != nil:
			o.Counts = r.Done
			for p := range o.Inputs {
				if !settled[p] {
					t.Errorf("input %d, %+v, unsettled at the counts", p, o.Inputs[p].Event)
				}
			}
		default:
			t.Errorf("a result with nothing set: %+v", r)
		}
	}
	if o.after {
		t.Error("Run yielded after its counts or its error, which must be last")
	}
	for _, sha := range loose {
		t.Errorf("progress of %s, which no echoed input derives, with no timeline inference after it", sha)
	}
	return o
}

// Derivation maps each content SHA-256 and each part to the positions of the echoed inputs a
// result may derive from.
type Derivation struct {
	bySHA  map[string][]int
	byPart map[string][]int
}

// Echo records the input echoed at position p.
func (d *Derivation) Echo(p int, in docinfer.Input) {
	if d.bySHA == nil {
		d.bySHA, d.byPart = map[string][]int{}, map[string][]int{}
	}
	switch out := in.Event.Output; {
	case out != nil:
		d.bySHA[out.SHA256] = append(d.bySHA[out.SHA256], p)
		if out.Kind == dispatch.AudioOutput || (out.Kind == dispatch.RecordOutput && out.MediaType == dispatch.MediaAudioPlan) {
			d.byPart[in.Event.Part.ID] = append(d.byPart[in.Event.Part.ID], p)
		}
	case in.Metadata != "":
		s := SHA(in.Metadata)
		d.bySHA[s] = append(d.bySHA[s], p)
	}
}

// Derived returns what r is, in words, and the positions of the echoed inputs it derives from,
// none for a result that derives from no input.
func (d *Derivation) Derived(r docinfer.Result) (string, []int) {
	var positions []int
	add := func(sha string) {
		for _, p := range d.bySHA[sha] {
			if !slices.Contains(positions, p) {
				positions = append(positions, p)
			}
		}
	}
	switch {
	case r.Inference != nil:
		inf := r.Inference
		if inf.Capability == docinfer.CapabilityTranscription {
			positions = slices.Clone(d.byPart[inf.Part])
		} else {
			add(inf.ContentSHA256[0])
		}
		if inf.TextSHA256 != "" && positions != nil {
			for _, p := range positions {
				if !slices.Contains(d.bySHA[inf.TextSHA256], p) {
					d.bySHA[inf.TextSHA256] = append(d.bySHA[inf.TextSHA256], p)
				}
			}
		}
		return fmt.Sprintf("the %s inference of %v", inf.Capability, inf.ContentSHA256), positions
	case r.Progress != nil:
		add(r.Progress.ContentSHA256)
		return "progress of " + r.Progress.ContentSHA256, positions
	case r.Batch != nil:
		for _, s := range r.Batch.Sources {
			if s.SHA256 != "" {
				add(s.SHA256)
			}
			if s.SHA256 == "" || (s.Kind == "metadata" && s.Output != nil) {
				add(s.Output.SHA256)
			}
		}
		return fmt.Sprintf("a batch of %d sources", len(r.Batch.Sources)), positions
	}
	return "", nil
}

// Chunks returns every chunk of o's batches, in order, each placed with its source and part.
func (o Outcome) Chunks() []Placed {
	var out []Placed
	for _, b := range o.Batches {
		for _, c := range b.Chunks {
			s := b.Sources[c.Source]
			out = append(out, Placed{c, s, b.Parts[s.Part]})
		}
	}
	return out
}

// Placed is a batch's chunk with the source and the part it came from.
type Placed struct {
	Chunk  docinfer.Chunk
	Source docinfer.Source
	Part   dispatch.Part
}

// PlainText is a text of two paragraphs, and Markdown, a heading over a paragraph.
const (
	PlainText = "The first paragraph is short.\n\nThe second paragraph is a little longer than the first."
	Markdown  = "# Heading\n\nA Markdown paragraph under it."
)

// CheckCounts fails t unless o's counts are want, account for every chunk of its batches, and
// count no extraction.
func CheckCounts(t *testing.T, o Outcome, want docinfer.Counts) {
	t.Helper()
	if o.Counts == nil {
		t.Fatal("Run yielded no counts")
	}
	got, _ := json.Marshal(o.Counts)
	w, _ := json.Marshal(want)
	if !bytes.Equal(got, w) {
		t.Errorf("counts\n got %s\nwant %s", got, w)
	}
	if n := len(o.Chunks()); o.Counts.Embedded+o.Counts.Rejected != n {
		t.Errorf("Embedded %d + Rejected %d, want the %d chunks of the batches", o.Counts.Embedded, o.Counts.Rejected, n)
	}
	if o.Counts.Extraction != nil || o.Counts.Tokens.Extraction != nil {
		t.Errorf("counts of an unasked capability: %s", got)
	}
}
