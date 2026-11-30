package docinfer_test

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/format/completions"
)

func TestBoundsArePerCapability(t *testing.T) {
	capabilities := []docinfer.Capability{
		docinfer.CapabilityVision, docinfer.CapabilityTranscription, docinfer.CapabilityExtraction, docinfer.CapabilityEmbeddings,
	}
	for _, held := range capabilities {
		t.Run(string(held), func(t *testing.T) {
			route := &pipelinetest.BoundedRoute{}
			e := pipelinetest.BoundEndpoint(t, held, route)
			p := pipelinetest.NewPipeline(t, pipelinetest.BoundConfig(t, e, pipelinetest.NewBounds(t, 1, 1, 1, 1)))
			content := dispatch.NewMemoryContent()
			inputs := pipelinetest.Seq(pipelinetest.BoundInput(t, content, docinfer.CapabilityVision, 0), pipelinetest.BoundInput(t, content, docinfer.CapabilityTranscription, 0),
				pipelinetest.BoundInput(t, content, docinfer.CapabilityEmbeddings, 0))

			made := make(chan docinfer.Capability, 64)
			results := func(yield func(docinfer.Result, error) bool) {
				for r, err := range p.Run(t.Context(), content, inputs, pipelinetest.Extracting(false)) {
					switch {
					case r.Inference != nil:
						made <- r.Inference.Capability
					case r.Batch != nil && slices.ContainsFunc(r.Batch.Sources, func(s docinfer.Source) bool { return s.Kind == "output" }):
						made <- docinfer.CapabilityEmbeddings
					}
					if !yield(r, err) {
						return
					}
				}
			}
			done := make(chan pipelinetest.Outcome, 1)
			go func() { done <- pipelinetest.Collect(t, results) }()
			route.Gate.Await(t, 1)
			others := map[docinfer.Capability]bool{}
			for _, c := range capabilities {
				if c != held {
					others[c] = true
				}
			}
			for len(others) > 0 {
				delete(others, pipelinetest.Receive(t, made, fmt.Sprintf("result of %v while %s's slot is held", slices.Sorted(maps.Keys(others)), held)))
			}
			route.Gate.Open()
			if o := pipelinetest.Receive(t, done, "outcome of the job"); o.Err != nil {
				t.Errorf("Run: %v", o.Err)
			}
		})
	}
}

type panicTransport struct{}

var errTransportDefect = errors.New("round trip: a defect in the host's transport")

func (panicTransport) RoundTrip(*http.Request) (*http.Response, error) { panic(errTransportDefect) }

func TestBoundsFreeTheSlotOnPanic(t *testing.T) {
	e := pipelinetest.BoundEndpoint(t, "", nil)
	b := pipelinetest.NewBounds(t, 1, 1, 1, 1)
	content := dispatch.NewMemoryContent()
	in := pipelinetest.Seq(pipelinetest.BoundInput(t, content, docinfer.CapabilityEmbeddings, 0))

	client, err := ai.New(e.URL(), &http.Client{Transport: panicTransport{}}, completions.New(completions.Options{}), ai.Options{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := pipelinetest.BoundConfig(t, e, b)
	cfg.Embeddings.Client = client
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, in, docinfer.Options{}))
	}()
	if v := panicked; v != errTransportDefect {
		t.Fatalf("Run over a panicking transport panicked with %v, want the transport's %v", v, errTransportDefect)
	}
	next := pipelinetest.RunJob(t, t.Context(), pipelinetest.NewPipeline(t, pipelinetest.BoundConfig(t, e, b)), content, in, docinfer.Options{})
	if o := pipelinetest.Receive(t, next, "outcome of the job after the panic"); o.Err != nil {
		t.Errorf("the job after the panic: %v", o.Err)
	}
}
