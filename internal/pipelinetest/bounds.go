package pipelinetest

import (
	"context"
	"fmt"
	"iter"
	"sync"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
)

// BoundedRoute holds a capability's requests at Gate and counts them: the most in flight at once
// and the number sent.
type BoundedRoute struct {
	Gate aitest.Gate

	mu   sync.Mutex
	in   int
	most int
	sent int
}

func (b *BoundedRoute) enter(ctx context.Context) error {
	b.mu.Lock()
	b.in++
	b.sent++
	b.most = max(b.most, b.in)
	b.mu.Unlock()
	err := b.Gate.Wait(ctx)
	b.mu.Lock()
	b.in--
	b.mu.Unlock()
	return err
}

// Counts returns the most requests in flight at once and the number sent.
func (b *BoundedRoute) Counts() (most, sent int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.most, b.sent
}

// BoundEndpoint serves every capability, holding the requests of capability on route.
func BoundEndpoint(t *testing.T, capability docinfer.Capability, route *BoundedRoute) *aitest.Endpoint {
	t.Helper()
	gated := func(c docinfer.Capability, ctx context.Context) aitest.Reply {
		if c != capability {
			return nil
		}
		if err := route.enter(ctx); err != nil {
			return aitest.ErrorReply{Status: 503, Message: err.Error()}
		}
		return nil
	}
	return aitest.Serve(t, aitest.Routes{
		ChatCompletions: func(ctx context.Context, req aitest.ChatRequest) aitest.Reply {
			if req.Stream {
				if r := gated(docinfer.CapabilityExtraction, ctx); r != nil {
					return r
				}
				return aitest.ChatReply{Chunks: ExtractPieces}
			}
			if r := gated(docinfer.CapabilityVision, ctx); r != nil {
				return r
			}
			return aitest.ChatReply{Text: Description}
		},
		Transcriptions: func(ctx context.Context, _ aitest.TranscriptionRequest) aitest.Reply {
			if r := gated(docinfer.CapabilityTranscription, ctx); r != nil {
				return r
			}
			return aitest.TranscriptionReply{Text: Said0}
		},
		Embeddings: func(ctx context.Context, req aitest.EmbeddingRequest) aitest.Reply {
			if r := gated(docinfer.CapabilityEmbeddings, ctx); r != nil {
				return r
			}
			return EmbedAll(ctx, req)
		},
	})
}

// BoundConfig returns a configuration over e of every capability, held to bounds.
func BoundConfig(t *testing.T, e *aitest.Endpoint, bounds *docinfer.Bounds) docinfer.Config {
	t.Helper()
	return RunConfig(t, e, func(c *docinfer.Config) {
		c.Vision = &docinfer.Vision{Client: NewClient(t, e.URL(), ai.TranscribeRoute), Model: VisionModel, Served: VisionServed, Prompt: VisionPrompt, MaxTokens: VisionTokens}
		c.Transcription = &docinfer.Transcription{Client: NewClient(t, e.URL(), ai.TranscribeRoute), Model: TranscriptionModel, Served: TranscriptionServed, Language: TranscriptionLang}
		c.Extraction = &docinfer.Extraction{Client: NewClient(t, e.URL(), ai.TranscribeRoute), Model: ExtractModel, Served: ExtractServed, MaxTokens: ExtractTokens, WindowRunes: ExtractWindow}
		c.Bounds = bounds
		c.Pending = 64
		c.EmbedBatch = 1
	})
}

// BoundInput returns the i-th input of capability, its content put into content.
func BoundInput(t *testing.T, content *dispatch.MemoryContent, capability docinfer.Capability, i int) docinfer.Input {
	t.Helper()
	switch capability {
	case docinfer.CapabilityVision:
		return ImageInput(t, content, fmt.Appendf(nil, "image %d", i), ImageType)
	case docinfer.CapabilityTranscription:
		in := WindowInput(t, content, Win{Index: 0, Clip: fmt.Sprintf("clip %d", i)})
		in.Event.Part.ID = fmt.Sprintf("/talk-%d.mp3", i)
		return in
	default:
		return OutputInput(t, content, ChildPart, dispatch.TextOutput, fmt.Sprintf("Text number %d.", i))
	}
}

// RunJob runs p over inputs in the background, returning a channel the run's [Outcome] arrives on.
func RunJob(t *testing.T, ctx context.Context, p *docinfer.Pipeline, content dispatch.Content, inputs iter.Seq2[docinfer.Input, error], opts docinfer.Options) <-chan Outcome {
	done := make(chan Outcome, 1)
	go func() { done <- Collect(t, p.Run(ctx, content, inputs, opts)) }()
	return done
}
