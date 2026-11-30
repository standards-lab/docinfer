package pipelinetest

import (
	"bytes"
	"net/http"
	"slices"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
	"github.com/standards-lab/go-ai/format"
	"github.com/standards-lab/go-ai/format/completions"
	"github.com/standards-lab/go-ai/protocol"
)

// VisionModel, VisionServed, VisionPrompt, and VisionTokens are the vision model every test
// pipeline requests, its served name, its prompt, and its token cap; Description is its reply.
const (
	VisionModel  = "vision-model"
	VisionServed = "org/vision-1"
	VisionPrompt = "Describe the image."
	VisionTokens = 300
	Description  = "A red square on a white page.\n\nA small grey caption below."
)

// ImageBytes is a test image, and ImageType its media type.
var (
	ImageBytes = []byte("\x89PNG\r\n\x1a\n not really a png")
	ImageType  = "image/png"
)

// VisionConfig returns a configuration over e that describes images in wireFormat, completions'
// when it is nil, with edit, when it isn't nil, applied to it.
func VisionConfig(t *testing.T, e *aitest.Endpoint, wireFormat format.Format, edit func(*docinfer.Config)) docinfer.Config {
	t.Helper()
	if wireFormat == nil {
		wireFormat = completions.New(completions.Options{})
	}
	client, err := ai.New(e.URL(), http.DefaultClient, wireFormat, ai.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return RunConfig(t, e, func(c *docinfer.Config) {
		c.Vision = &docinfer.Vision{
			Client: client, Model: VisionModel, Served: VisionServed, Prompt: VisionPrompt, MaxTokens: VisionTokens,
			Reasoning: protocol.ReasoningEffortLow,
		}
		if edit != nil {
			edit(c)
		}
	})
}

// ImageInput returns the input of [ChildPart]'s image of data, put into content when content
// isn't nil.
func ImageInput(t *testing.T, content *dispatch.MemoryContent, data []byte, mediaType string) docinfer.Input {
	t.Helper()
	sum := SHA(string(data))
	if content != nil {
		if err := content.Put(t.Context(), sum, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}
	return docinfer.Input{Event: dispatch.Event{
		Part:   ChildPart,
		Stage:  TextStage,
		Output: &dispatch.Output{Kind: dispatch.ImageOutput, Name: "image", MediaType: mediaType, SHA256: sum},
	}}
}

// CheckVisionRequest fails t unless req is the unstreamed vision request of [ImageBytes].
func CheckVisionRequest(t *testing.T, req aitest.ChatRequest) {
	t.Helper()
	if req.Model != VisionModel || req.MaxTokens != VisionTokens || req.ReasoningEffort != "low" || req.Stream {
		t.Errorf("request: model %q, max tokens %d, effort %q, stream %t; want %q, %d, low, unstreamed",
			req.Model, req.MaxTokens, req.ReasoningEffort, req.Stream, VisionModel, VisionTokens)
	}
	if len(req.Messages) != 1 {
		t.Fatalf("request of %d messages, want 1", len(req.Messages))
	}
	m := req.Messages[0]
	if m.Role != "user" || m.Text != VisionPrompt || len(m.Images) != 1 {
		t.Fatalf("message: role %q, text %q, %d images; want user, %q, 1", m.Role, m.Text, len(m.Images), VisionPrompt)
	}
	if img := m.Images[0]; img.MediaType != ImageType || !bytes.Equal(img.Data, ImageBytes) || img.URL != "" {
		t.Errorf("image: media type %q, %d bytes, URL %q; want a data URL of %s and the image's bytes",
			img.MediaType, len(img.Data), img.URL, ImageType)
	}
}

// OneInference returns o's one inference, failing t unless it is the vision inference of
// [ImageBytes].
func OneInference(t *testing.T, o Outcome) docinfer.Inference {
	t.Helper()
	if len(o.Inferences) != 1 {
		t.Fatalf("%d inferences, want 1", len(o.Inferences))
	}
	inf := o.Inferences[0]
	if inf.Capability != docinfer.CapabilityVision || inf.Part != ChildPart.ID ||
		!slices.Equal(inf.ContentSHA256, []string{SHA(string(ImageBytes))}) {
		t.Errorf("inference of capability %q, part %q, content %v; want the test image's", inf.Capability, inf.Part, inf.ContentSHA256)
	}
	return inf
}
