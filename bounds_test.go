package docinfer_test

import (
	"context"
	"errors"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
)

func slotWaits(b *docinfer.Bounds, capability docinfer.Capability) <-chan struct{} {
	waits := make(chan struct{}, 64)
	docinfer.OnSlotWait(b, func(c docinfer.Capability) {
		if c == capability {
			waits <- struct{}{}
		}
	})
	return waits
}

func TestBoundsCapRequestsInFlight(t *testing.T) {
	bounds := map[docinfer.Capability]int{
		docinfer.CapabilityVision:        2,
		docinfer.CapabilityTranscription: 3,
		docinfer.CapabilityExtraction:    1,
		docinfer.CapabilityEmbeddings:    4,
	}
	for capability, bound := range bounds {
		t.Run(string(capability), func(t *testing.T) {
			b := pipelinetest.NewBounds(t, bounds[docinfer.CapabilityVision], bounds[docinfer.CapabilityTranscription],
				bounds[docinfer.CapabilityExtraction], bounds[docinfer.CapabilityEmbeddings])
			waits := slotWaits(b, capability)
			route := &pipelinetest.BoundedRoute{}
			e := pipelinetest.BoundEndpoint(t, capability, route)
			var opts docinfer.Options
			if capability == docinfer.CapabilityExtraction {
				opts = pipelinetest.Extracting(false)
			}

			total := 3*bound + 1
			content := dispatch.NewMemoryContent()
			inputs := make([][]docinfer.Input, 2)
			for i := range total {
				inputs[i%2] = append(inputs[i%2], pipelinetest.BoundInput(t, content, capability, i))
			}
			var jobs []<-chan pipelinetest.Outcome
			for _, in := range inputs {
				p := pipelinetest.NewPipeline(t, pipelinetest.BoundConfig(t, e, b))
				jobs = append(jobs, pipelinetest.RunJob(t, t.Context(), p, content, pipelinetest.Seq(in...), opts))
			}
			route.Gate.Await(t, bound)
			awaitWaiters(t, waits, total-bound)
			for done := range total {
				want := min(bound, total-done)
				route.Gate.Await(t, want)
				if parked := route.Gate.Parked(); parked != want {
					t.Fatalf("after %d requests done, %d parked, want the bound's %d", done, parked, want)
				}
				route.Gate.Release(1)
			}
			for _, job := range jobs {
				if o := pipelinetest.Receive(t, job, "outcome of a job"); o.Err != nil {
					t.Errorf("a bounded job: %v", o.Err)
				}
			}
			if most, sent := route.Counts(); most != bound || sent != total {
				t.Errorf("%d %s requests, at most %d at once; want %d, at most the bound %d", sent, capability, most, total, bound)
			}
		})
	}
}

func TestBoundsWaitEndsWithTheContext(t *testing.T) {
	route := &pipelinetest.BoundedRoute{}
	e := pipelinetest.BoundEndpoint(t, docinfer.CapabilityEmbeddings, route)
	b := pipelinetest.NewBounds(t, 1, 1, 1, 1)
	waits := slotWaits(b, docinfer.CapabilityEmbeddings)
	content := dispatch.NewMemoryContent()

	holder := pipelinetest.RunJob(t, t.Context(), pipelinetest.NewPipeline(t, pipelinetest.BoundConfig(t, e, b)), content,
		pipelinetest.Seq(pipelinetest.BoundInput(t, content, docinfer.CapabilityEmbeddings, 0)), docinfer.Options{})
	route.Gate.Await(t, 1)
	ctx, cancel := context.WithCancel(t.Context())
	waiter := pipelinetest.RunJob(t, ctx, pipelinetest.NewPipeline(t, pipelinetest.BoundConfig(t, e, b)), content,
		pipelinetest.Seq(pipelinetest.BoundInput(t, content, docinfer.CapabilityEmbeddings, 1)), docinfer.Options{})
	awaitWaiters(t, waits, 1)
	cancel()
	if o := pipelinetest.Receive(t, waiter, "outcome of the cancelled job"); !errors.Is(o.Err, context.Canceled) {
		t.Errorf("a job waiting for a slot, its context cancelled: %v, want context.Canceled", o.Err)
	}
	route.Gate.Open()
	if o := pipelinetest.Receive(t, holder, "outcome of the job holding the slot"); o.Err != nil {
		t.Errorf("the job holding the slot: %v", o.Err)
	}
	if _, sent := route.Counts(); sent != 1 {
		t.Errorf("the endpoint received %d embeddings requests, want only the slot holder's", sent)
	}
}
