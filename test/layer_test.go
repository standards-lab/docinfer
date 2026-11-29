package docinfer_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai/aitest"
)

func TestRunCountsLayerWords(t *testing.T) {
	cases := []struct {
		name, text string
		want       int
	}{
		{"empty", "", 0},
		{"whitespace and punctuation", " \n\t-- . , ; ! ", 0},
		{"plain words", "A red square on a white page.", 7},
		{"digits are words", "Page 12 of 340", 4},
		{"punctuation splits", "state-of-the-art, e.g. x/y", 8},
		{"letters beside digits", "A4 v2.0 2026-11-27", 6},
		{"other scripts", "Größe 文書 Привет мир", 4},
		{"symbols split", "café + naïve = $5 €", 3},
		{"markdown", "# Title\n\n- **bold** item\n- `code`", 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, threshold := range []int{tc.want, tc.want + 1} {
				if threshold == 0 {
					continue
				}
				e := pipelinetest.ServeLayers(t, aitest.ChatReply{Text: pipelinetest.Description}, nil)
				content := dispatch.NewMemoryContent()
				inputs := pipelinetest.Seq(pipelinetest.LayerText(t, content, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, tc.text), pipelinetest.LayerImage(t, content, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1))

				o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, pipelinetest.LayerConfig(t, e, threshold, 1, false)).Run(t.Context(), content, inputs, docinfer.Options{}))
				if o.Err != nil {
					t.Fatal(o.Err)
				}
				if got, want := o.Counts.Vision.Skipped == 1, threshold <= tc.want; got != want {
					t.Errorf("%q at LayerWords %d: skipped %t, want %t, the text holding %d words", tc.text, threshold, got, want, tc.want)
				}
			}
		})
	}
}

func TestLayerWordsKeysNothing(t *testing.T) {
	held := docinfer.Key(docinfer.Vision{Model: "m", Served: "s", MaxTokens: 1}.Identity(), pipelinetest.SHA("content"))
	for _, n := range []int{1, 40, 1000} {
		if k := docinfer.Key(docinfer.Vision{Model: "m", Served: "s", MaxTokens: 1, LayerWords: n}.Identity(), pipelinetest.SHA("content")); k != held {
			t.Errorf("LayerWords %d keys %s, want the held description's %s", n, k, held)
		}
	}
	unset := validConfig(t).Vision.Identity()
	for _, n := range []int{1, 40} {
		cfg := validConfig(t)
		cfg.Vision.LayerWords = n
		p, err := docinfer.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := *p.Profile().Vision, unset; got != want {
			t.Errorf("LayerWords %d: Profile.Vision %+v, want %+v", n, got, want)
		}
	}
}

const (
	atLayer    = "one two three four five"
	belowLayer = "one two three four"
)

var pdfChild = dispatch.Part{ID: "/scan%2Fattached.pdf", Name: "attached.pdf", Size: 4096, SHA256: strings.Repeat("9", 64),
	Parent: "/", Depth: 1, Where: "scan/attached.pdf"}

func TestRunSkipsPagesWithALayer(t *testing.T) {
	type build func(*testing.T, *dispatch.MemoryContent) []docinfer.Input
	cases := []struct {
		name      string
		threshold int
		inputs    build
		described []int
	}{
		{"at the threshold", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, atLayer), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1)}
		}, nil},
		{"above the threshold", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1)}
		}, nil},
		{"below the threshold", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, belowLayer), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1)}
		}, []int{1}},
		{"a page with no layer", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{
				pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1),
				pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 2),
			}
		}, []int{2}},
		{"another page's text", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 2)}
		}, []int{1}},
		{"a TIFF page of the picture stage", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{
				pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, jpegStage, 1),
				pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, jpegStage, 2),
			}
		}, []int{1, 2}},
		{"a text of another stage", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, jpegStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, jpegStage, 1)}
		}, []int{1}},
		{"text and image of different parts", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, c, "", pdfChild, pipelinetest.PDFStage, 1)}
		}, []int{1}},
		{"text and image of different inputs", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.LayerText(t, c, "a.pdf", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, c, "b.pdf", pipelinetest.PDFPart, pipelinetest.PDFStage, 1)}
		}, []int{1}},
		{"inputs interleaved", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{
				pipelinetest.LayerText(t, c, "a.pdf", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerText(t, c, "b.pdf", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, atLayer),
				pipelinetest.LayerImage(t, c, "a.pdf", pipelinetest.PDFPart, pipelinetest.PDFStage, 1), pipelinetest.LayerImage(t, c, "b.pdf", pipelinetest.PDFPart, pipelinetest.PDFStage, 1),
			}
		}, nil},
		{"texts before their images", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{
				pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 2, pipelinetest.AboveLayer+" Page two."),
				pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 2),
			}
		}, nil},
		{"an image after its part's own event", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{
				pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerText(t, c, "", pdfChild, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer+" Its child."),
				{Event: dispatch.Event{Part: pipelinetest.PDFPart, Stage: pipelinetest.PDFStage, Outcome: dispatch.Prepared, Outputs: 1}},
				pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1), pipelinetest.LayerImage(t, c, "", pdfChild, pipelinetest.PDFStage, 1),
			}
		}, []int{3}},
		{"two images of one page", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			again := pipelinetest.ImageInput(t, c, fmt.Appendf(slices.Clone(pipelinetest.ImageBytes), " page 1 again"), pipelinetest.ImageType)
			again.Event.Part, again.Event.Stage, again.Event.Output.Meta = pipelinetest.PDFPart, pipelinetest.PDFStage, pipelinetest.LayerMeta(1)
			return []docinfer.Input{pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1), again}
		}, []int{2}},
		{"an image before its text", pipelinetest.LayerThreshold, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1), pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer)}
		}, []int{0}},
		{"a threshold of 0", 0, func(t *testing.T, c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.LayerText(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, c, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1)}
		}, []int{1}},
	}
	for _, tc := range cases {
		for _, pending := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s pending=%d", tc.name, pending), func(t *testing.T) {
				e := pipelinetest.ServeLayers(t, aitest.ChatReply{Text: pipelinetest.Description, PromptTokens: 11, CompletionTokens: 7}, nil)
				cfg := pipelinetest.LayerConfig(t, e, tc.threshold, pending, false)
				content := dispatch.NewMemoryContent()
				inputs := tc.inputs(t, content)

				o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
				if o.Err != nil {
					t.Fatal(o.Err)
				}
				if len(o.Inputs) != len(inputs) {
					t.Fatalf("%d inputs echoed, want %d", len(o.Inputs), len(inputs))
				}
				var images, texts int
				var want, skipped []string
				for i, in := range inputs {
					if in.Event.Output == nil {
						continue
					}
					switch in.Event.Output.Kind {
					case dispatch.TextOutput:
						texts++
					case dispatch.ImageOutput:
						images++
						if slices.Contains(tc.described, i) {
							want = append(want, in.Event.Output.SHA256)
						} else {
							skipped = append(skipped, in.Event.Output.SHA256)
						}
					}
				}
				if n := int(e.Vision.Load()); n != len(want) {
					t.Errorf("%d vision requests, want %d", n, len(want))
				}
				var got []string
				for _, inf := range pipelinetest.VisionInferences(o) {
					if inf.Outcome != docinfer.OutcomeDescribed {
						t.Errorf("inference %+v, want described", inf)
					}
					got = append(got, inf.ContentSHA256...)
				}
				slices.Sort(got)
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Errorf("inferences of images %v, want %v", got, want)
				}
				for _, s := range skipped {
					values, err := cfg.Cache.Get(t.Context(), docinfer.Key(visionID, s))
					if err != nil {
						t.Fatal(err)
					}
					if values[0] != nil {
						t.Errorf("skipped image %s held %s", s, values[0])
					}
				}
				c := o.Counts
				if c == nil {
					t.Fatal("Run yielded no counts")
				}
				wantVision := docinfer.VisionCounts{Described: len(want), Requests: len(want), Skipped: len(skipped)}
				if *c.Vision != wantVision || c.Images != images || c.Texts != texts {
					t.Errorf("counts: vision %+v, images %d, texts %d; want %+v, %d, %d", *c.Vision, c.Images, c.Texts, wantVision, images, texts)
				}
				outputs := map[string]bool{}
				for _, p := range o.Chunks() {
					if p.Source.Kind == "output" {
						outputs[p.Source.Output.SHA256] = true
					}
				}
				if len(outputs) != texts {
					t.Errorf("chunks of %d text outputs, want each of the %d", len(outputs), texts)
				}
			})
		}
	}
}

func TestRunSkipOnRedelivery(t *testing.T) {
	e := pipelinetest.ServeLayers(t, aitest.ErrorReply{Status: 500, Message: "broke"}, nil)
	p := pipelinetest.NewPipeline(t, pipelinetest.LayerConfig(t, e, pipelinetest.LayerThreshold, 4, false))
	content := dispatch.NewMemoryContent()
	inputs := []docinfer.Input{
		pipelinetest.LayerText(t, content, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1, pipelinetest.AboveLayer), pipelinetest.LayerImage(t, content, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 1),
		pipelinetest.LayerImage(t, content, "", pipelinetest.PDFPart, pipelinetest.PDFStage, 2),
	}

	o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
	if o.Err == nil || docinfer.Permanent(o.Err) {
		t.Fatalf("Run: %v, want an error not permanent", o.Err)
	}
	if n := e.Vision.Load(); n != 1 {
		t.Errorf("%d vision requests, want page 2's alone", n)
	}

	for range 2 {
		before := e.Vision.Load()
		o = pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{Final: true}))
		if o.Err != nil {
			t.Fatalf("the final Run: %v, want the job to go on", o.Err)
		}
		if n := e.Vision.Load() - before; n != 1 {
			t.Errorf("the final Run sent %d vision requests, want page 2's alone", n)
		}
		infs := pipelinetest.VisionInferences(o)
		if len(infs) != 1 || infs[0].Outcome != docinfer.OutcomeFailed ||
			!slices.Equal(infs[0].ContentSHA256, []string{inputs[2].Event.Output.SHA256}) {
			t.Errorf("vision inferences %+v, want page 2's failed alone", infs)
		}
		if *o.Counts.Vision != (docinfer.VisionCounts{Failed: 1, Requests: 1, Skipped: 1}) || o.Counts.Texts != 1 || o.Counts.Images != 2 {
			t.Errorf("counts %+v, vision %+v; want page 1 skipped, page 2 failed, the text chunked", o.Counts, *o.Counts.Vision)
		}
	}
}
