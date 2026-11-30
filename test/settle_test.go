package docinfer_test

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
)

func settleEndpoint(t *testing.T, said map[string]string, replies map[string]aitest.Reply) *aitest.Endpoint {
	t.Helper()
	return aitest.Serve(t, aitest.Routes{
		ChatCompletions: func(_ context.Context, req aitest.ChatRequest) aitest.Reply {
			if req.Stream {
				return aitest.ChatReply{Chunks: []string{`{"total":`, `1}`}, PromptTokens: 4, CompletionTokens: 2}
			}
			if r, ok := replies["image"]; ok {
				return r
			}
			return aitest.ChatReply{Text: pipelinetest.Description, PromptTokens: 7, CompletionTokens: 3}
		},
		Transcriptions: func(_ context.Context, req aitest.TranscriptionRequest) aitest.Reply {
			clip := string(req.File)
			if r, ok := replies[clip]; ok {
				return r
			}
			text, ok := said[clip]
			if !ok {
				t.Errorf("a transcription of clip %q, which no window says", clip)
				return aitest.ErrorReply{Status: 418, Message: "no such clip"}
			}
			return aitest.TranscriptionReply{Text: text, InputTokens: 5, OutputTokens: 2}
		},
		Embeddings: pipelinetest.EmbedAll,
	})
}

func settleConfig(t *testing.T, e *aitest.Endpoint, edit func(*docinfer.Config)) docinfer.Config {
	t.Helper()
	client := pipelinetest.NewClient(t, e.URL(), ai.TranscribeRoute)
	return pipelinetest.ExtractConfig(t, e, func(c *docinfer.Config) {
		c.Vision = &docinfer.Vision{Client: client, Model: pipelinetest.VisionModel, Served: pipelinetest.VisionServed, MaxTokens: pipelinetest.VisionTokens}
		c.Transcription = &docinfer.Transcription{Client: client, Model: pipelinetest.TranscriptionModel, Served: pipelinetest.TranscriptionServed}
		if edit != nil {
			edit(c)
		}
	})
}

func saying(windows ...pipelinetest.Win) map[string]string {
	said := map[string]string{}
	for _, w := range windows {
		said[w.Clip] = w.Said
	}
	return said
}

func settlesAfter(t *testing.T, o pipelinetest.Outcome) []int {
	t.Helper()
	var (
		d                pipelinetest.Derivation
		echoAt, settleAt = map[int]int{}, map[int]int{}
		last             = map[int]int{}
		n                int
	)
	for i, r := range o.All {
		switch {
		case r.Input != nil:
			d.Echo(n, *r.Input)
			echoAt[n] = i
			n++
		case r.Settled != nil:
			settleAt[*r.Settled] = i
		default:
			_, positions := d.Derived(r)
			for _, p := range positions {
				last[p] = i
			}
		}
	}
	var none []int
	for p := range n {
		at, ok := settleAt[p]
		l, derived := last[p]
		switch {
		case !ok:
			t.Errorf("input %d never settled", p)
		case derived && at < l:
			t.Errorf("input %d settled at result %d, before result %d derived from it", p, at, l)
		case !derived && at != echoAt[p]+1:
			t.Errorf("input %d, from which nothing derives, settled at result %d, want right after its echo at %d", p, at, echoAt[p])
		}
		if !derived {
			none = append(none, p)
		}
	}
	return none
}

func TestRunSettlesEveryInput(t *testing.T) {
	e := settleEndpoint(t, saying(win0, win1, win2), nil)
	content := dispatch.NewMemoryContent()
	pass := passThrough()
	inputs := []docinfer.Input{
		pass[0],
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText),
		pipelinetest.WindowInput(t, content, win0),
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.MarkdownOutput, pipelinetest.Markdown),
		pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType),
		pass[1],
		planInput(t, content, dispatch.MediaAudioPlan, 3),
		pipelinetest.WindowInput(t, content, win1),
		planInput(t, content, dispatch.MediaVideoPlan, 1),
		pipelinetest.WindowInput(t, content, win2),
		pipelinetest.MetadataInput(),
		pass[2],
	}
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, settleConfig(t, e, nil)).Run(t.Context(), content, pipelinetest.Seq(inputs...), pipelinetest.Extracting(false)))
	echoes(t, o, inputs)
	if none, want := settlesAfter(t, o), []int{0, 5, 8, 11}; !slices.Equal(none, want) {
		t.Errorf("inputs %v had no derived results, want %v", none, want)
	}
	if kinds := capabilities(o); kinds[docinfer.CapabilityVision] != 1 || kinds[docinfer.CapabilityTranscription] != 1 || kinds[docinfer.CapabilityExtraction] != 4 {
		t.Errorf("inferences by capability %v, want a description, a transcript, and 4 extractions", kinds)
	}
}

func capabilities(o pipelinetest.Outcome) map[docinfer.Capability]int {
	kinds := map[docinfer.Capability]int{}
	for _, inf := range o.Inferences {
		kinds[inf.Capability]++
	}
	return kinds
}

func TestRunWindowGroupSettles(t *testing.T) {
	open1 := win1
	open1.After = ""
	cases := []struct {
		name   string
		inputs func(content *dispatch.MemoryContent) []docinfer.Input
		before bool
	}{
		{"plan count", func(c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.WindowInput(t, c, win0), planInput(t, c, dispatch.MediaAudioPlan, 2), pipelinetest.WindowInput(t, c, win1)}
		}, true},
		{"last window", func(c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.WindowInput(t, c, win0), pipelinetest.WindowInput(t, c, open1)}
		}, true},
		{"end of inputs", func(c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.WindowInput(t, c, win0), pipelinetest.WindowInput(t, c, win1)}
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := settleEndpoint(t, saying(win0, win1), nil)
			p := pipelinetest.NewPipeline(t, settleConfig(t, e, nil))
			content := dispatch.NewMemoryContent()
			inputs := tc.inputs(content)
			release := make(chan struct{})
			var late, ended atomic.Bool
			stream := endsBefore(release, &late, inputs...)
			if !tc.before {
				stream = endsFlagged(&ended, inputs...)
			}
			results := settling(p.Run(t.Context(), content, stream, pipelinetest.Extracting(false)), len(inputs), release, func() {
				if !tc.before && !ended.Load() {
					t.Error("the group settled before the inputs ended")
				}
			})
			o := pipelinetest.Collect(t, results)
			if late.Load() {
				t.Error("the group didn't settle until the inputs ended")
			}
			if none := settlesAfter(t, o); len(none) != 0 {
				t.Errorf("inputs %v had no derived results, want each the group's", none)
			}
			if kinds := capabilities(o); kinds[docinfer.CapabilityTranscription] != 1 || kinds[docinfer.CapabilityExtraction] != 1 || len(o.Batches) == 0 {
				t.Errorf("inferences by capability %v and %d batches, want a transcript, its extraction, and its batches", kinds, len(o.Batches))
			}
			first := slices.IndexFunc(o.All, func(r docinfer.Result) bool { return r.Settled != nil })
			if first < 0 || first+len(inputs) > len(o.All) {
				t.Fatalf("settlements from result %d of %d, want the group's %d", first, len(o.All), len(inputs))
			}
			for i := first; i < first+len(inputs); i++ {
				if o.All[i].Settled == nil {
					t.Errorf("result %d is %+v, between the group's settlements", i, o.All[i])
				}
			}
		})
	}
}

func endsFlagged(ended *atomic.Bool, inputs ...docinfer.Input) iter.Seq2[docinfer.Input, error] {
	return func(yield func(docinfer.Input, error) bool) {
		for _, in := range inputs {
			if !yield(in, nil) {
				return
			}
		}
		ended.Store(true)
	}
}

func settling(results iter.Seq2[docinfer.Result, error], n int, release chan struct{}, check func()) iter.Seq2[docinfer.Result, error] {
	return func(yield func(docinfer.Result, error) bool) {
		var once sync.Once
		settled := 0
		for r, err := range results {
			if r.Settled != nil {
				check()
				if settled++; settled == n {
					once.Do(func() { close(release) })
				}
			}
			if !yield(r, err) {
				return
			}
		}
	}
}

func TestRunSettlesFailures(t *testing.T) {
	refused := pipelinetest.Win{Index: 1, Clip: "clip refused", After: "18-20", Before: "8-10"}
	failed := pipelinetest.Win{Index: 2, Clip: "clip failed", Before: "18-20", After: "28-30"}
	e := settleEndpoint(t, saying(win0), map[string]aitest.Reply{
		refused.Clip: aitest.ErrorReply{Status: 400, Message: "clip refused"},
		failed.Clip:  aitest.ErrorReply{Status: 500, Message: "broke"},
		"image":      aitest.ErrorReply{Status: 500, Message: "broke"},
	})
	content := dispatch.NewMemoryContent()
	inputs := []docinfer.Input{
		planInput(t, content, dispatch.MediaAudioPlan, 4),
		pipelinetest.WindowInput(t, content, win0),
		pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType),
		pipelinetest.WindowInput(t, content, refused),
		pipelinetest.WindowInput(t, content, failed),
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText),
	}
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, settleConfig(t, e, nil)).Run(t.Context(), content, pipelinetest.Seq(inputs...), pipelinetest.Extracting(true)))
	echoes(t, o, inputs)
	if none := settlesAfter(t, o); len(none) != 0 {
		t.Errorf("inputs %v had no derived results, want each its own", none)
	}
	var tr, img *docinfer.Inference
	for i, inf := range o.Inferences {
		switch inf.Capability {
		case docinfer.CapabilityTranscription:
			tr = &o.Inferences[i]
		case docinfer.CapabilityVision:
			img = &o.Inferences[i]
		}
	}
	if tr == nil || tr.Outcome != docinfer.OutcomeFailed || !slices.Equal(tr.Failed, []int{1, 2, 3}) {
		t.Errorf("transcript %+v, want failed, windows 1 to 3 listed", tr)
	}
	if img == nil || img.Outcome != docinfer.OutcomeFailed {
		t.Errorf("image inference %+v, want failed", img)
	}
}

func TestRunSettlesOnce(t *testing.T) {
	said := map[string]string{}
	content := dispatch.NewMemoryContent()
	var inputs []docinfer.Input
	for g := range 3 {
		part := pipelinetest.AudioPart
		part.ID = fmt.Sprintf("/talk%d.mp3", g)
		var group []docinfer.Input
		for i := range 2 {
			w := pipelinetest.Win{Index: i, Clip: fmt.Sprintf("part %d clip %d", g, i), Said: fmt.Sprintf("part %d window %d says a few words", g, i)}
			if i == 0 {
				w.After = "8-10"
			} else {
				w.Before = "8-10"
			}
			said[w.Clip] = w.Said
			group = append(group, pipelinetest.WindowInput(t, content, w))
		}
		if g != 1 {
			group = append(group, planInput(t, content, dispatch.MediaAudioPlan, 2))
		}
		for _, in := range group {
			in.Event.Part = part
			inputs = append(inputs,
				in,
				pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, fmt.Sprintf("Text %d of part %d, of a few words.", len(inputs), g)),
				passThrough()[len(inputs)%3],
				pipelinetest.ImageInput(t, content, fmt.Appendf(nil, "image %d", len(inputs)), pipelinetest.ImageType),
				pipelinetest.MetadataInput(),
			)
		}
	}
	e := settleEndpoint(t, said, nil)
	p := pipelinetest.NewPipeline(t, settleConfig(t, e, func(c *docinfer.Config) {
		c.Pending = 2
		c.EmbedBatch = 1
	}))
	for range 5 {
		o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
		echoes(t, o, inputs)
		if len(o.Settled) != len(inputs) {
			t.Errorf("%d settlements, want one for each of the %d inputs", len(o.Settled), len(inputs))
		}
	}
}
