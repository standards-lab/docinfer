package pipelinetest

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai/aitest"
)

// LayerThreshold is the words a page's text layer holds at least for vision to skip its image.
const LayerThreshold = 5

// AboveLayer is a text layer above [LayerThreshold].
const AboveLayer = "The scanned page holds a full paragraph of text."

// LayerMeta returns the metadata of page of a two-page document.
func LayerMeta(page int) map[string]string {
	return map[string]string{dispatch.MetaPage: strconv.Itoa(page), dispatch.MetaCount: "2"}
}

// LayerText returns the input of page's text layer, text, from part's stage under origin.
func LayerText(t *testing.T, content *dispatch.MemoryContent, origin string, part dispatch.Part, stage dispatch.Identity, page int, text string) docinfer.Input {
	t.Helper()
	in := OutputInput(t, content, part, dispatch.TextOutput, text)
	in.Event.Stage, in.Origin, in.Event.Output.Meta = stage, origin, LayerMeta(page)
	return in
}

// LayerImage returns the input of page's image from part's stage under origin.
func LayerImage(t *testing.T, content *dispatch.MemoryContent, origin string, part dispatch.Part, stage dispatch.Identity, page int) docinfer.Input {
	t.Helper()
	data := fmt.Appendf(slices.Clone(ImageBytes), " %s %s %s page %d", origin, part.ID, stage.Name, page)
	in := ImageInput(t, content, data, ImageType)
	in.Event.Part, in.Event.Stage, in.Origin, in.Event.Output.Meta = part, stage, origin, LayerMeta(page)
	return in
}

// LayerEndpoint is a test endpoint that counts its vision requests.
type LayerEndpoint struct {
	*aitest.Endpoint
	Vision atomic.Int64
}

// ServeLayers serves vision's reply to every unstreamed chat request and extract's, when it isn't
// nil, to every streamed one.
func ServeLayers(t *testing.T, vision aitest.Reply, extract func(aitest.ChatRequest) aitest.Reply) *LayerEndpoint {
	t.Helper()
	e := &LayerEndpoint{}
	e.Endpoint = aitest.Serve(t, aitest.Routes{
		ChatCompletions: func(_ context.Context, req aitest.ChatRequest) aitest.Reply {
			if req.Stream && extract != nil {
				return extract(req)
			}
			e.Vision.Add(1)
			return vision
		},
		Embeddings: EmbedAll,
	})
	return e
}

// LayerConfig returns a configuration over e that describes images, skipping a page whose text
// layer holds threshold words, with pending inputs, and extracts when extract is set.
func LayerConfig(t *testing.T, e *LayerEndpoint, threshold, pending int, extract bool) docinfer.Config {
	t.Helper()
	return VisionConfig(t, e.Endpoint, nil, func(c *docinfer.Config) {
		c.Vision.LayerWords, c.Pending = threshold, pending
		if extract {
			x := ExtractConfig(t, e.Endpoint, nil)
			c.Extraction = x.Extraction
		}
	})
}

// VisionInferences returns o's vision inferences, in order.
func VisionInferences(o Outcome) []docinfer.Inference {
	var out []docinfer.Inference
	for _, inf := range o.Inferences {
		if inf.Capability == docinfer.CapabilityVision {
			out = append(out, inf)
		}
	}
	return out
}
