package docinfer_test

import (
	"context"
	"strings"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai/aitest"
)

func TestRunJoinsImage(t *testing.T) {
	gate := &aitest.Gate{}
	e := aitest.Serve(t, aitest.Routes{
		ChatCompletions: func(ctx context.Context, req aitest.ChatRequest) aitest.Reply {
			pipelinetest.CheckVisionRequest(t, req)
			if err := gate.Wait(ctx); err != nil {
				return aitest.ErrorReply{Status: 503, Message: err.Error()}
			}
			return aitest.ChatReply{Text: pipelinetest.Description, PromptTokens: 11, CompletionTokens: 7}
		},
		Embeddings: pipelinetest.EmbedAll,
	})
	p := pipelinetest.NewPipeline(t, pipelinetest.VisionConfig(t, e, nil, nil))
	waits := make(chan struct{}, 64)
	docinfer.OnWait(p, func() { waits <- struct{}{} })
	content := dispatch.NewMemoryContent()
	in := pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType)

	leader := startRun(t, p, content, in, docinfer.Options{})
	gate.Await(t, 1)
	waiter := startRun(t, p, content, in, docinfer.Options{})
	awaitWaiters(t, waits, 1)
	gate.Open()

	lo, wo := leader.outcome(t), waiter.outcome(t)
	for _, o := range []pipelinetest.Outcome{lo, wo} {
		if o.Err != nil {
			t.Fatal(o.Err)
		}
	}
	chats := 0
	for _, r := range e.Requests() {
		if strings.HasSuffix(r.Path, "/chat/completions") {
			chats++
		}
	}
	if chats != 1 {
		t.Errorf("%d vision requests, want 1", chats)
	}
	if inf := pipelinetest.OneInference(t, lo); inf.Held || inf.Text != pipelinetest.Description {
		t.Errorf("the leader's inference %+v, want made", inf)
	}
	if inf := pipelinetest.OneInference(t, wo); !inf.Held || inf.Text != pipelinetest.Description || inf.Usage != (docinfer.Usage{}) {
		t.Errorf("the waiter's inference %+v, want held, with no usage", inf)
	}
	if wo.Counts.Vision == nil || *wo.Counts.Vision != (docinfer.VisionCounts{Described: 1, Held: 1}) ||
		*wo.Counts.Tokens.Vision != (docinfer.Usage{}) {
		t.Errorf("the waiter's vision counts %+v, tokens %+v; want described and held, no tokens", wo.Counts.Vision, wo.Counts.Tokens.Vision)
	}
	if lo.Counts.Vision == nil || *lo.Counts.Vision != (docinfer.VisionCounts{Described: 1, Requests: 1}) {
		t.Errorf("the leader's vision counts %+v, want described by its one request", lo.Counts.Vision)
	}
}
