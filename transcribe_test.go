package docinfer_test

import (
	"strings"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
)

func TestRunJoinsWindow(t *testing.T) {
	only := pipelinetest.Win{Index: 0, Clip: "the only clip", Said: pipelinetest.Said0}
	s := pipelinetest.SpeakerOf(ai.TranscribeRoute, only)
	s.Gate = &aitest.Gate{}
	e := s.Serve(t)
	p := pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil))
	waits := make(chan struct{}, 64)
	docinfer.OnWait(p, func() { waits <- struct{}{} })
	content := dispatch.NewMemoryContent()
	in := pipelinetest.WindowInput(t, content, only)

	leader := startRun(t, p, content, in, docinfer.Options{})
	s.Gate.Await(t, 1)
	waiter := startRun(t, p, content, in, docinfer.Options{})
	awaitWaiters(t, waits, 1)
	s.Gate.Open()

	lo, wo := leader.outcome(t), waiter.outcome(t)
	transcriptions := 0
	for _, r := range e.Requests() {
		if strings.HasSuffix(r.Path, "/audio/transcriptions") {
			transcriptions++
		}
	}
	if transcriptions != 1 {
		t.Errorf("%d transcription requests, want 1", transcriptions)
	}
	tr := pipelinetest.JoinedAt(t, []string{pipelinetest.Said0})
	pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, lo, pipelinetest.SHA(only.Clip)), docinfer.OutcomeTranscribed, tr, nil, false)
	pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, wo, pipelinetest.SHA(only.Clip)), docinfer.OutcomeTranscribed, tr, nil, true)
	if got := *wo.Counts.Transcription; got != (docinfer.TranscriptionCounts{Transcribed: 1, Held: 1, Transcripts: 1}) ||
		*wo.Counts.Tokens.Transcription != (docinfer.Usage{}) {
		t.Errorf("the waiter's transcription counts %+v, tokens %+v; want transcribed and held, no tokens", got, wo.Counts.Tokens.Transcription)
	}
	if got := *lo.Counts.Transcription; got != (docinfer.TranscriptionCounts{Transcribed: 1, Requests: 1, Transcripts: 1}) {
		t.Errorf("the leader's transcription counts %+v, want transcribed by its one request", got)
	}
}
