package docinfer_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai/aitest"
)

func passThrough() []docinfer.Input {
	return []docinfer.Input{
		{Event: dispatch.Event{Part: pipelinetest.ChildPart, Stage: pipelinetest.TextStage, Warning: &dispatch.Warning{Tool: "office", Where: "word/document.xml", What: "a field is unreadable"}}},
		{Event: dispatch.Event{Part: pipelinetest.ChildPart, Stage: pipelinetest.TextStage, Outcome: dispatch.Prepared, Outputs: 2}},
		{Event: dispatch.Event{Part: dispatch.Part{ID: "/big", Parent: "/", Depth: 1}, Outcome: dispatch.Limited, Reason: "past the parts cap"}},
	}
}

func echoes(t *testing.T, o pipelinetest.Outcome, inputs []docinfer.Input) {
	t.Helper()
	if o.Err != nil {
		t.Fatalf("Run: %v", o.Err)
	}
	if !slices.EqualFunc(o.Inputs, inputs, func(a, b docinfer.Input) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("Run echoed %d inputs, want each of the %d once, in pull order:\n got %+v\nwant %+v", len(o.Inputs), len(inputs), o.Inputs, inputs)
	}
}

func TestRunEchoesEveryInput(t *testing.T) {
	e := settleEndpoint(t, saying(win0, win1, win2), nil)
	config := func() docinfer.Config { return settleConfig(t, e, nil) }
	content := dispatch.NewMemoryContent()
	work := []docinfer.Input{
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText),
		pipelinetest.WindowInput(t, content, win0),
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.MarkdownOutput, pipelinetest.Markdown),
		pipelinetest.ImageInput(t, content, pipelinetest.ImageBytes, pipelinetest.ImageType),
		planInput(t, content, dispatch.MediaAudioPlan, 3),
		pipelinetest.WindowInput(t, content, win1),
		planInput(t, content, dispatch.MediaVideoPlan, 1),
		pipelinetest.WindowInput(t, content, win2),
		pipelinetest.MetadataInput(),
	}
	pass := passThrough()
	all := slices.Concat(pass[:1], work[:4], pass[1:2], work[4:], pass[2:])

	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, config()).Run(t.Context(), content, pipelinetest.Seq(all...), pipelinetest.Extracting(false)))
	echoes(t, o, all)
	if kinds := capabilities(o); kinds[docinfer.CapabilityVision] != 1 || kinds[docinfer.CapabilityTranscription] != 1 || kinds[docinfer.CapabilityExtraction] != 4 {
		t.Errorf("inferences by capability %v, want a description, a transcript, and 4 extractions", kinds)
	}
	sources := map[string]bool{}
	for _, c := range o.Chunks() {
		sources[c.Source.Kind] = true
	}
	for _, k := range []string{"output", "metadata", "vision", "transcript"} {
		if !sources[k] {
			t.Errorf("no batch holds a chunk of kind %s", k)
		}
	}
	if len(o.Progress) == 0 {
		t.Error("no extraction progress")
	}

	without := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, config()).Run(t.Context(), content, pipelinetest.Seq(work...), pipelinetest.Extracting(false)))
	echoes(t, without, work)
	if o.Counts == nil || without.Counts == nil {
		t.Fatal("a run yielded no counts")
	}
	if !reflect.DeepEqual(*o.Counts, *without.Counts) {
		t.Errorf("counts with the passed-through inputs\n %+v\nwant those without them\n %+v", *o.Counts, *without.Counts)
	}
}

func TestRunPassesThrough(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, nil))
	inputs := passThrough()
	o := pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), pipelinetest.Seq(inputs...), docinfer.Options{}))
	echoes(t, o, inputs)
	if o.Results != 2*len(inputs)+1 || o.Counts == nil {
		t.Fatalf("%d results, want %d echoes, each followed by its settlement, and the counts", o.Results, len(inputs))
	}
	for i := range inputs {
		if echo, settled := o.All[2*i], o.All[2*i+1]; echo.Input == nil || settled.Settled == nil || *settled.Settled != i {
			t.Errorf("results %d and %d are %+v and %+v, want input %d's echo, then its settlement", 2*i, 2*i+1, echo, settled, i)
		}
	}
	if *o.Counts != (docinfer.Counts{}) {
		t.Errorf("counts %+v, want none", *o.Counts)
	}
	if n := len(e.Requests()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

func TestRunEchoesOnce(t *testing.T) {
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
	p := pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, func(c *docinfer.Config) {
		c.Pending = 2
		c.EmbedBatch = 1
	}))
	content := dispatch.NewMemoryContent()
	var inputs []docinfer.Input
	for i := range 30 {
		switch i % 3 {
		case 0:
			inputs = append(inputs, pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, fmt.Sprintf("Text number %d, of a few words.", i)))
		case 1:
			inputs = append(inputs, passThrough()[i%2])
		default:
			inputs = append(inputs, pipelinetest.MetadataInput())
		}
	}
	for range 5 {
		echoes(t, pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{})), inputs)
	}
}
