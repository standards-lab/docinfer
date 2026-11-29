package docinfer_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
	"github.com/standards-lab/go-ai/format/completions"
	"github.com/standards-lab/go-ai/format/messages"
)

const (
	said1 = "three four five six seven eight nine ten"
	said2 = "nine ten eleven twelve"
)

var (
	win0 = pipelinetest.Win{Index: 0, Clip: "clip 0", Said: pipelinetest.Said0, After: "8-10"}
	win1 = pipelinetest.Win{Index: 1, Clip: "clip 1", Said: said1, Before: "8-10", After: "18-20"}
	win2 = pipelinetest.Win{Index: 2, Clip: "clip 2", Said: said2, Before: "18-20"}
)

func planInput(t *testing.T, content *dispatch.MemoryContent, mediaType string, n int) docinfer.Input {
	t.Helper()
	windows := make([]map[string]any, n)
	for i := range windows {
		windows[i] = map[string]any{"index": i, "start": 10 * i, "end": 10*i + 10, "cut": "silence"}
	}
	b, err := json.Marshal(map[string]any{"duration": 10 * n, "limit": 30, "overlap": 2, "windows": windows, "seams": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := content.Put(t.Context(), pipelinetest.SHA(string(b)), strings.NewReader(string(b))); err != nil {
		t.Fatal(err)
	}
	return docinfer.Input{Event: dispatch.Event{
		Part:   pipelinetest.AudioPart,
		Stage:  pipelinetest.AudioStage,
		Output: &dispatch.Output{Kind: dispatch.RecordOutput, Name: "plan", MediaType: mediaType, SHA256: pipelinetest.SHA(string(b))},
	}}
}

func transcriptionID(t *testing.T, mode ai.TranscriptionMode) docinfer.Identity {
	t.Helper()
	return docinfer.Transcription{
		Client: pipelinetest.NewClient(t, "http://localhost/v1", mode), Model: pipelinetest.TranscriptionModel, Served: pipelinetest.TranscriptionServed, Language: pipelinetest.TranscriptionLang,
	}.Identity()
}

func heldWindow(t *testing.T, cache docinfer.Cache, mode ai.TranscriptionMode, clip string) *docinfer.Held {
	t.Helper()
	values, err := cache.Get(t.Context(), docinfer.Key(transcriptionID(t, mode), pipelinetest.SHA(clip)))
	if err != nil {
		t.Fatal(err)
	}
	if values[0] == nil {
		return nil
	}
	var h docinfer.Held
	if err := json.Unmarshal(values[0], &h); err != nil {
		t.Fatalf("the held transcript: %v", err)
	}
	return &h
}

func shas(clips ...string) []string {
	out := make([]string, len(clips))
	for i, c := range clips {
		if c != "" {
			out[i] = pipelinetest.SHA(c)
		}
	}
	return out
}

func transcriptCounts(o pipelinetest.Outcome, windows int, tc docinfer.TranscriptionCounts, made int, held bool) docinfer.Counts {
	chunks := len(o.Chunks())
	c := docinfer.Counts{
		Windows: windows, Transcription: &tc, Embedded: chunks,
		Tokens: docinfer.Tokens{Transcription: &docinfer.Usage{Input: 5 * made, Output: 2 * made}},
	}
	if held {
		c.Held = chunks
	} else if chunks > 0 {
		c.Requests, c.Tokens.Embeddings.Input = 1, 3*chunks
	}
	return c
}

func endsBefore(release <-chan struct{}, late *atomic.Bool, inputs ...docinfer.Input) iter.Seq2[docinfer.Input, error] {
	return func(yield func(docinfer.Input, error) bool) {
		for _, in := range inputs {
			if !yield(in, nil) {
				return
			}
		}
		select {
		case <-release:
		case <-time.After(pipelinetest.Failsafe):
			late.Store(true)
		}
	}
}

func releasing(results iter.Seq2[docinfer.Result, error], release chan struct{}) iter.Seq2[docinfer.Result, error] {
	return func(yield func(docinfer.Result, error) bool) {
		var once sync.Once
		for r, err := range results {
			if r.Inference != nil {
				once.Do(func() { close(release) })
			}
			if !yield(r, err) {
				return
			}
		}
	}
}

func TestRunTranscribesWindows(t *testing.T) {
	for _, mode := range []ai.TranscriptionMode{ai.TranscribeRoute, ai.TranscribeChat} {
		t.Run(mode.String(), func(t *testing.T) {
			e := pipelinetest.SpeakerOf(mode, win0, win1, win2).Serve(t)
			cfg := pipelinetest.TranscriptionConfig(t, e, mode, nil)
			p := pipelinetest.NewPipeline(t, cfg)
			content := dispatch.NewMemoryContent()
			inputs := []docinfer.Input{pipelinetest.WindowInput(t, content, win0), pipelinetest.WindowInput(t, content, win1), pipelinetest.WindowInput(t, content, win2)}

			o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
			inf := pipelinetest.Transcript(t, o, shas(win0.Clip, win1.Clip, win2.Clip)...)
			tr := pipelinetest.JoinedAt(t, []string{pipelinetest.Said0, said1, said2}, 2, 2)
			if len(tr.Seams) != 2 || !tr.Seams[0].Matched || !tr.Seams[1].Matched {
				t.Fatalf("the test's windows join with seams %+v, want both matched", tr.Seams)
			}
			pipelinetest.CheckTranscript(t, inf, docinfer.OutcomeTranscribed, tr, nil, false)
			if inf.Usage != (docinfer.Usage{Input: 15, Output: 6}) {
				t.Errorf("transcript's usage %+v, want its three requests'", inf.Usage)
			}
			for _, w := range []pipelinetest.Win{win0, win1, win2} {
				if h := heldWindow(t, cfg.Cache, mode, w.Clip); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Text: w.Said}) {
					t.Errorf("window %d held as %+v, want its transcript", w.Index, h)
				}
			}
			pieces, _ := cfg.Chunker.Split(t.Context(), tr.Text())
			chunks := o.Chunks()
			if len(chunks) != len(pieces) || len(pieces) < 2 {
				t.Fatalf("%d chunks, want the transcript's %d", len(chunks), len(pieces))
			}
			for i, c := range chunks {
				s := c.Source
				if c.Chunk.Text != pieces[i].Text || c.Chunk.Vector == "" || s.Kind != "transcript" || s.SHA256 != pipelinetest.SHA(tr.Text()) ||
					s.Incomplete != "" || s.Stage == nil || *s.Stage != pipelinetest.AudioStage || s.Output == nil ||
					!reflect.DeepEqual(*s.Output, *inputs[0].Event.Output) || c.Part.ID != pipelinetest.AudioPart.ID {
					t.Errorf("chunk %d: %+v of source %+v, want %q of the transcript, the first window its output", i, c.Chunk, s, pieces[i].Text)
				}
			}
			pipelinetest.CheckCounts(t, o, transcriptCounts(o, 3, docinfer.TranscriptionCounts{Transcribed: 3, Requests: 3, Transcripts: 1, SeamsMatched: 2}, 3, false))

			requests := len(e.Requests())
			o = pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), pipelinetest.Seq(inputs...), docinfer.Options{}))
			if n := len(e.Requests()); n != requests {
				t.Errorf("the second run sent %d requests, want none", n-requests)
			}
			inf = pipelinetest.Transcript(t, o, shas(win0.Clip, win1.Clip, win2.Clip)...)
			pipelinetest.CheckTranscript(t, inf, docinfer.OutcomeTranscribed, tr, nil, true)
			if inf.Usage != (docinfer.Usage{}) {
				t.Errorf("the held transcript's usage %+v, want none", inf.Usage)
			}
			pipelinetest.CheckCounts(t, o, transcriptCounts(o, 3, docinfer.TranscriptionCounts{Transcribed: 3, Held: 3, Transcripts: 1, SeamsMatched: 2}, 0, true))
		})
	}
}

func TestRunWindowGroupEnds(t *testing.T) {
	open1 := win1
	open1.After, open1.Said = "", said1
	cases := []struct {
		name   string
		inputs func(content *dispatch.MemoryContent) []docinfer.Input
		before bool
	}{
		{"plan count", func(c *dispatch.MemoryContent) []docinfer.Input {
			return []docinfer.Input{pipelinetest.WindowInput(t, c, win0), pipelinetest.WindowInput(t, c, win1), planInput(t, c, dispatch.MediaAudioPlan, 2)}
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
			e := pipelinetest.SpeakerOf(ai.TranscribeRoute, win0, win1).Serve(t)
			p := pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil))
			content := dispatch.NewMemoryContent()
			inputs := tc.inputs(content)
			var o pipelinetest.Outcome
			if tc.before {
				release := make(chan struct{})
				var late atomic.Bool
				o = pipelinetest.Collect(t, releasing(p.Run(t.Context(), content, endsBefore(release, &late, inputs...), docinfer.Options{}), release))
				if late.Load() {
					t.Error("the group wasn't joined until the inputs ended")
				}
			} else {
				o = pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
			}
			inf := pipelinetest.Transcript(t, o, shas(win0.Clip, win1.Clip)...)
			pipelinetest.CheckTranscript(t, inf, docinfer.OutcomeTranscribed, pipelinetest.JoinedAt(t, []string{pipelinetest.Said0, said1}, 2), nil, false)
		})
	}
}

func TestRunVideoPlanEndsNoGroup(t *testing.T) {
	e := pipelinetest.SpeakerOf(ai.TranscribeRoute, win0, win1).Serve(t)
	p := pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, func(c *docinfer.Config) { c.Pending = 1 }))
	content := dispatch.NewMemoryContent()
	inputs := pipelinetest.Seq(planInput(t, content, dispatch.MediaVideoPlan, 1), pipelinetest.WindowInput(t, content, win0), pipelinetest.WindowInput(t, content, win1))
	o := pipelinetest.Collect(t, p.Run(t.Context(), content, inputs, docinfer.Options{}))
	inf := pipelinetest.Transcript(t, o, shas(win0.Clip, win1.Clip)...)
	pipelinetest.CheckTranscript(t, inf, docinfer.OutcomeTranscribed, pipelinetest.JoinedAt(t, []string{pipelinetest.Said0, said1}, 2), nil, false)
}

func TestRunWindowPlacement(t *testing.T) {
	again := pipelinetest.Win{Index: 0, Clip: "clip 0 again", Said: "not this one", After: "8-10"}
	e := pipelinetest.SpeakerOf(ai.TranscribeRoute, win0, win1, win2, again).Serve(t)
	p := pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil))
	content := dispatch.NewMemoryContent()
	inputs := pipelinetest.Seq(pipelinetest.WindowInput(t, content, win2), pipelinetest.WindowInput(t, content, win0), pipelinetest.WindowInput(t, content, again), pipelinetest.WindowInput(t, content, win1))
	o := pipelinetest.Collect(t, p.Run(t.Context(), content, inputs, docinfer.Options{}))
	inf := pipelinetest.Transcript(t, o, shas(win0.Clip, win1.Clip, win2.Clip)...)
	pipelinetest.CheckTranscript(t, inf, docinfer.OutcomeTranscribed, pipelinetest.JoinedAt(t, []string{pipelinetest.Said0, said1, said2}, 2, 2), nil, false)
	for _, r := range e.Requests() {
		if strings.Contains(string(r.Body), again.Clip) {
			t.Error("the repeated index was transcribed")
		}
	}
	pipelinetest.CheckCounts(t, o, transcriptCounts(o, 4, docinfer.TranscriptionCounts{Transcribed: 3, Unplaced: 1, Requests: 3, Transcripts: 1, SeamsMatched: 2}, 3, false))
}

func TestRunWindowPastPlanCount(t *testing.T) {
	open2 := win2
	open2.After = "28-30"
	e := pipelinetest.SpeakerOf(ai.TranscribeRoute, win0, win1, open2).Serve(t)
	cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)
	p := pipelinetest.NewPipeline(t, cfg)
	content := dispatch.NewMemoryContent()
	inputs := []docinfer.Input{pipelinetest.WindowInput(t, content, win0), pipelinetest.WindowInput(t, content, win1), pipelinetest.WindowInput(t, content, open2),
		planInput(t, content, dispatch.MediaAudioPlan, 2)}

	o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
	inf := pipelinetest.Transcript(t, o, shas(win0.Clip, win1.Clip)...)
	pipelinetest.CheckTranscript(t, inf, docinfer.OutcomeTranscribed, pipelinetest.JoinedAt(t, []string{pipelinetest.Said0, said1}, 2), nil, false)
	if inf.Usage != (docinfer.Usage{Input: 10, Output: 4}) {
		t.Errorf("transcript's usage %+v, want its two windows'", inf.Usage)
	}
	pipelinetest.CheckCounts(t, o, transcriptCounts(o, 3, docinfer.TranscriptionCounts{Transcribed: 2, Unplaced: 1, Requests: 3, Transcripts: 1, SeamsMatched: 1}, 3, false))

	o = pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
	pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, o, shas(win0.Clip, win1.Clip)...), docinfer.OutcomeTranscribed, pipelinetest.JoinedAt(t, []string{pipelinetest.Said0, said1}, 2), nil, true)
	pipelinetest.CheckCounts(t, o, transcriptCounts(o, 3, docinfer.TranscriptionCounts{Transcribed: 2, Unplaced: 1, Held: 2, Transcripts: 1, SeamsMatched: 1}, 0, true))
}

type recording struct {
	origin  string
	part    dispatch.Part
	windows []pipelinetest.Win
}

func recordingOf(origin string) recording {
	part := dispatch.Part{ID: "/", Name: origin, Size: 4096, SHA256: pipelinetest.SHA(origin)}
	say := func(said string) string {
		words := strings.Fields(said)
		for i, w := range words {
			words[i] = origin + "-" + w
		}
		return strings.Join(words, " ")
	}
	windows := []pipelinetest.Win{win0, win1, win2}
	for i := range windows {
		windows[i].Clip = origin + " " + windows[i].Clip
		windows[i].Said = say(windows[i].Said)
	}
	return recording{origin: origin, part: part, windows: windows}
}

func (rc recording) input(t *testing.T, content *dispatch.MemoryContent, stage dispatch.Identity, w pipelinetest.Win) docinfer.Input {
	t.Helper()
	in := pipelinetest.WindowInput(t, content, w)
	in.Event.Part, in.Event.Stage, in.Origin = rc.part, stage, rc.origin
	return in
}

func TestRunWindowGroupsPerInput(t *testing.T) {
	stages := map[string]dispatch.Identity{"audio": pipelinetest.AudioStage, "video": {Name: "video", Version: "1", Config: "v0"}}
	for name, stage := range stages {
		t.Run(name, func(t *testing.T) {
			recordings := []recording{recordingOf("a.wav"), recordingOf("b.wav"), recordingOf("c.wav")}
			var all []pipelinetest.Win
			for _, rc := range recordings {
				all = append(all, rc.windows...)
			}
			again := recordings[1].windows[1]
			again.Clip, again.Said = "b.wav clip 1 again", "not this one"
			all = append(all, again)
			e := pipelinetest.SpeakerOf(ai.TranscribeRoute, all...).Serve(t)
			cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)
			p := pipelinetest.NewPipeline(t, cfg)
			content := dispatch.NewMemoryContent()
			var inputs []docinfer.Input
			for i := range 3 {
				for _, rc := range recordings {
					inputs = append(inputs, rc.input(t, content, stage, rc.windows[i]))
					if rc.origin == "b.wav" && i == 1 {
						inputs = append(inputs, rc.input(t, content, stage, again))
					}
				}
			}

			o := pipelinetest.Collect(t, p.Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{}))
			if o.Err != nil {
				t.Fatalf("Run: %v", o.Err)
			}
			if len(o.Inferences) != len(recordings) {
				t.Fatalf("%d transcripts, want one per input, %d", len(o.Inferences), len(recordings))
			}
			chunks := o.Chunks()
			for _, rc := range recordings {
				i := slices.IndexFunc(o.Inferences, func(inf docinfer.Inference) bool { return inf.Origin == rc.origin })
				if i < 0 {
					t.Errorf("no transcript of input %s", rc.origin)
					continue
				}
				inf := o.Inferences[i]
				if inf.Part != rc.part.ID || !slices.Equal(inf.ContentSHA256, shas(rc.windows[0].Clip, rc.windows[1].Clip, rc.windows[2].Clip)) {
					t.Errorf("input %s's transcript of part %q, contents %v; want its own three windows", rc.origin, inf.Part, inf.ContentSHA256)
				}
				tr := pipelinetest.JoinedAt(t, []string{rc.windows[0].Said, rc.windows[1].Said, rc.windows[2].Said}, 2, 2)
				pipelinetest.CheckTranscript(t, inf, docinfer.OutcomeTranscribed, tr, nil, false)
				pieces, _ := cfg.Chunker.Split(t.Context(), tr.Text())
				var own []pipelinetest.Placed
				for _, c := range chunks {
					if c.Source.Origin == rc.origin {
						own = append(own, c)
					}
				}
				if len(own) != len(pieces) {
					t.Errorf("input %s has %d chunks, want its transcript's %d", rc.origin, len(own), len(pieces))
					continue
				}
				for j, c := range own {
					if c.Chunk.Text != pieces[j].Text || c.Part.ID != rc.part.ID || c.Part.SHA256 != rc.part.SHA256 || c.Source.SHA256 != pipelinetest.SHA(tr.Text()) || *c.Source.Stage != stage {
						t.Errorf("input %s's chunk %d: %q of part %+v, source %+v; want %q of its own transcript and part",
							rc.origin, j, c.Chunk.Text, c.Part, c.Source, pieces[j].Text)
					}
				}
			}
			if len(chunks) == 0 || slices.ContainsFunc(chunks, func(c pipelinetest.Placed) bool { return c.Source.Origin == "" }) {
				t.Errorf("%d chunks, some of no input", len(chunks))
			}
			for _, r := range e.Requests() {
				if strings.Contains(string(r.Body), again.Clip) {
					t.Error("the repeated index was transcribed")
				}
			}
			want := docinfer.TranscriptionCounts{Transcribed: 9, Unplaced: 1, Requests: 9, Transcripts: 3, SeamsMatched: 6}
			if tc := o.Counts.Transcription; o.Counts.Windows != 10 || *tc != want {
				t.Errorf("windows %d, counts %+v; want 10, %+v", o.Counts.Windows, *tc, want)
			}
			if tc := o.Counts.Transcription; tc.Transcribed+tc.Incomplete+tc.Refused+tc.Failed+tc.Unplaced != o.Counts.Windows {
				t.Errorf("counts %+v don't add up to the %d windows", *tc, o.Counts.Windows)
			}
		})
	}
}

func TestRunSeamSeconds(t *testing.T) {
	cases := []struct {
		name          string
		after, before string
		matched       bool
	}{
		{"after decides", "8-10", "9-10", true},
		{"after decides, short", "9-10", "8-10", false},
		{"before alone", "", "8-10", true},
		{"before alone, short", "", "9-10", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w0, w1 := win0, win1
			w0.After, w1.Before, w1.After = tc.after, tc.before, ""
			e := pipelinetest.SpeakerOf(ai.TranscribeRoute, w0, w1).Serve(t)
			p := pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, func(c *docinfer.Config) { c.Pending = 1 }))
			content := dispatch.NewMemoryContent()
			o := pipelinetest.Collect(t, p.Run(t.Context(), content,
				pipelinetest.Seq(planInput(t, content, dispatch.MediaAudioPlan, 2), pipelinetest.WindowInput(t, content, w0), pipelinetest.WindowInput(t, content, w1)), docinfer.Options{}))
			seconds := 1.0
			if tc.matched {
				seconds = 2
			}
			tr := pipelinetest.JoinedAt(t, []string{pipelinetest.Said0, said1}, seconds)
			if tr.Seams[0].Matched != tc.matched {
				t.Fatalf("the test's windows at %v seconds: matched %t, want %t", seconds, tr.Seams[0].Matched, tc.matched)
			}
			pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, o, shas(w0.Clip, w1.Clip)...), docinfer.OutcomeTranscribed, tr, nil, false)
			want := docinfer.TranscriptionCounts{Transcribed: 2, Requests: 2, Transcripts: 1, SeamsUnmatched: 1}
			if tc.matched {
				want.SeamsMatched, want.SeamsUnmatched = 1, 0
			}
			pipelinetest.CheckCounts(t, o, transcriptCounts(o, 2, want, 2, false))
		})
	}
}

func TestRunWindowsNotTranscribed(t *testing.T) {
	refusedText := (&ai.APIError{Status: 400, Message: "clip refused"}).Error()
	cases := []struct {
		name    string
		mode    ai.TranscriptionMode
		replies map[string]aitest.Reply
		final   bool
		plan    int
		outcome docinfer.Outcome
		held1   *docinfer.Held
		text1   string
		counts  docinfer.TranscriptionCounts
	}{
		{"refused and never cut", ai.TranscribeRoute, map[string]aitest.Reply{win1.Clip: aitest.ErrorReply{Status: 400, Message: "clip refused"}},
			false, 4, docinfer.OutcomeRefused, &docinfer.Held{Refused: refusedText}, "",
			docinfer.TranscriptionCounts{Transcribed: 2, Refused: 1, Requests: 3, Transcripts: 1, SeamsUnmatched: 3}},
		{"incomplete and never cut", ai.TranscribeChat, map[string]aitest.Reply{win1.Clip: aitest.ChatReply{Text: "three four five six", Finish: "length"}},
			false, 4, docinfer.OutcomeIncomplete, &docinfer.Held{Text: "three four five six", Incomplete: "max_output_tokens"}, "three four five six",
			docinfer.TranscriptionCounts{Transcribed: 2, Incomplete: 1, Requests: 3, Transcripts: 1, SeamsMatched: 1, SeamsUnmatched: 2}},
		{"failed on the last delivery", ai.TranscribeRoute, map[string]aitest.Reply{win1.Clip: aitest.ErrorReply{Status: 500, Message: "broke"}},
			true, 0, docinfer.OutcomeFailed, nil, "",
			docinfer.TranscriptionCounts{Transcribed: 2, Failed: 1, Requests: 3, Transcripts: 1, SeamsUnmatched: 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := pipelinetest.SpeakerOf(tc.mode, win0, win1, win2)
			s.Replies = tc.replies
			e := s.Serve(t)
			cfg := pipelinetest.TranscriptionConfig(t, e, tc.mode, nil)
			content := dispatch.NewMemoryContent()
			w2 := win2
			w2.After = "28-30"
			inputs := []docinfer.Input{pipelinetest.WindowInput(t, content, win0), pipelinetest.WindowInput(t, content, win1), pipelinetest.WindowInput(t, content, w2)}
			texts, contents, failed := []string{pipelinetest.Said0, tc.text1, said2}, []string{win0.Clip, win1.Clip, win2.Clip}, []int{1}
			if tc.plan > 0 {
				inputs = append(inputs, planInput(t, content, dispatch.MediaAudioPlan, tc.plan))
				texts, contents, failed = append(texts, ""), append(contents, ""), append(failed, 3)
			}
			o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(inputs...), docinfer.Options{Final: tc.final}))
			inf := pipelinetest.Transcript(t, o, shas(contents...)...)
			tr := pipelinetest.JoinedAt(t, texts, slices.Repeat([]float64{2}, len(texts)-1)...)
			pipelinetest.CheckTranscript(t, inf, tc.outcome, tr, failed, false)
			if h := heldWindow(t, cfg.Cache, tc.mode, win1.Clip); !reflect.DeepEqual(h, tc.held1) {
				t.Errorf("window 1 held as %+v, want %+v", h, tc.held1)
			}
			for _, c := range o.Chunks() {
				if c.Source.Kind != "transcript" || c.Source.Incomplete != string(tc.outcome) {
					t.Errorf("chunk source %+v, want kind transcript, incomplete for %s", c.Source, tc.outcome)
				}
			}
			pipelinetest.CheckCounts(t, o, transcriptCounts(o, 3, tc.counts, 2, false))
		})
	}
}

func TestRunWindowGroupWithinPending(t *testing.T) {
	e := pipelinetest.SpeakerOf(ai.TranscribeRoute, win0, win1, win2).Serve(t)
	p := pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, func(c *docinfer.Config) { c.Pending = 1 }))
	content := dispatch.NewMemoryContent()
	inputs := pipelinetest.Seq(pipelinetest.WindowInput(t, content, win0), pipelinetest.WindowInput(t, content, win1), pipelinetest.WindowInput(t, content, win2),
		pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, pipelinetest.PlainText))
	o := pipelinetest.Collect(t, p.Run(t.Context(), content, inputs, docinfer.Options{}))
	pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, o, shas(win0.Clip, win1.Clip, win2.Clip)...), docinfer.OutcomeTranscribed,
		pipelinetest.JoinedAt(t, []string{pipelinetest.Said0, said1, said2}, 2, 2), nil, false)
	if o.Counts.Texts != 1 {
		t.Errorf("counts %+v, want the text after the windows chunked too", o.Counts)
	}
}

func TestRunWindowDefects(t *testing.T) {
	cases := []struct {
		name string
		edit func(*docinfer.Input)
	}{
		{"media type", func(in *docinfer.Input) { in.Event.Output.MediaType = "audio/ogg" }},
		{"no index", func(in *docinfer.Input) { delete(in.Event.Output.Meta, dispatch.MetaWindow) }},
		{"negative index", func(in *docinfer.Input) { in.Event.Output.Meta[dispatch.MetaWindow] = "-1" }},
		{"bad seam", func(in *docinfer.Input) { in.Event.Output.Meta[dispatch.MetaSeamAfter] = "ten" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := pipelinetest.SpeakerOf(ai.TranscribeRoute, win0).Serve(t)
			content := dispatch.NewMemoryContent()
			in := pipelinetest.WindowInput(t, content, win0)
			tc.edit(&in)
			o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)).Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{Final: true}))
			if o.Err == nil || !docinfer.Permanent(o.Err) {
				t.Fatalf("Run: %v, want a permanent error", o.Err)
			}
			if n := len(e.Requests()); n != 0 {
				t.Errorf("%d requests, want none", n)
			}
			o = pipelinetest.Collect(t, pipelinetest.NewPipeline(t, pipelinetest.RunConfig(t, e, nil)).Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{}))
			if o.Err != nil {
				t.Fatalf("Run with transcription skipped: %v", o.Err)
			}
			pipelinetest.CheckCounts(t, o, docinfer.Counts{Windows: 1})
		})
	}
	mp3 := win0
	mp3.MediaType, mp3.After = "audio/mpeg", ""
	e := pipelinetest.SpeakerOf(ai.TranscribeRoute, mp3).Serve(t)
	content := dispatch.NewMemoryContent()
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.WindowInput(t, content, mp3)), docinfer.Options{}))
	pipelinetest.Transcript(t, o, pipelinetest.SHA(mp3.Clip))
	if body := string(e.Requests()[0].Body); !strings.Contains(body, `filename="window.mp3"`) {
		t.Errorf("an audio/mpeg window's upload %q, want it named window.mp3", body)
	}
}

func windowDefectError(t *testing.T) error {
	t.Helper()
	e := aitest.Serve(t, aitest.Routes{})
	content := dispatch.NewMemoryContent()
	w := win0
	w.MediaType = "audio/ogg"
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.WindowInput(t, content, w)), docinfer.Options{}))
	if o.Err == nil {
		t.Fatal("Run over an audio/ogg window yielded no error")
	}
	return o.Err
}

func TestRunWindowMissingContent(t *testing.T) {
	e := pipelinetest.SpeakerOf(ai.TranscribeRoute, win0).Serve(t)
	only := win0
	only.After = ""
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)).Run(t.Context(),
		dispatch.NewMemoryContent(), pipelinetest.Seq(pipelinetest.WindowInput(t, nil, only)), docinfer.Options{Final: true}))
	if _, ok := errors.AsType[*docinfer.MissingError](o.Err); !ok || docinfer.Permanent(o.Err) {
		t.Errorf("Run: %v, want a *MissingError, not permanent", o.Err)
	}
}

func runWindow(t *testing.T, cfg docinfer.Config, opts docinfer.Options) pipelinetest.Outcome {
	t.Helper()
	only := win0
	only.After = ""
	content := dispatch.NewMemoryContent()
	return pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(pipelinetest.WindowInput(t, content, only)), opts))
}

func windowStopped(t *testing.T, o pipelinetest.Outcome, e *aitest.Endpoint, cache docinfer.Cache, mode ai.TranscriptionMode) {
	t.Helper()
	if o.Counts != nil || len(o.Batches) > 0 || len(o.Inferences) > 0 {
		t.Error("a stopped run yielded inferences, batches, or counts")
	}
	if n := len(e.Requests()); n > 1 {
		t.Errorf("%d requests, want at most the one", n)
	}
	if h := heldWindow(t, cache, mode, win0.Clip); h != nil {
		t.Errorf("a stopped run held %+v", h)
	}
}

func TestRunWindowRefusedStatus(t *testing.T) {
	for _, status := range []int{400, 413, 415, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			s := pipelinetest.SpeakerOf(ai.TranscribeRoute)
			s.Replies[win0.Clip] = aitest.ErrorReply{Status: status, Message: "clip refused"}
			e := s.Serve(t)
			cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)
			o := runWindow(t, cfg, docinfer.Options{})
			pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, o, pipelinetest.SHA(win0.Clip)), docinfer.OutcomeRefused, pipelinetest.JoinedAt(t, []string{""}), []int{0}, false)
			want := (&ai.APIError{Status: status, Message: "clip refused"}).Error()
			if h := heldWindow(t, cfg.Cache, ai.TranscribeRoute, win0.Clip); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Refused: want}) {
				t.Errorf("held %+v, want the refusal", h)
			}
			pipelinetest.CheckCounts(t, o, transcriptCounts(o, 1, docinfer.TranscriptionCounts{Refused: 1, Requests: 1, Transcripts: 1}, 0, false))
		})
	}
}

func TestRunWindowPermanent(t *testing.T) {
	for _, status := range []int{401, 403, 404, 405, 409, 418, 451, 501, 505} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d final=%t", status, final), func(t *testing.T) {
				s := pipelinetest.SpeakerOf(ai.TranscribeRoute)
				s.Replies[win0.Clip] = aitest.ErrorReply{Status: status, Message: "no"}
				e := s.Serve(t)
				cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)
				o := runWindow(t, cfg, docinfer.Options{Final: final})
				if apiErr, ok := errors.AsType[*ai.APIError](o.Err); !ok || apiErr.Status != status {
					t.Fatalf("Run: %v, want the %d *ai.APIError", o.Err, status)
				}
				if !docinfer.Permanent(o.Err) {
					t.Errorf("Permanent(%v) is false", o.Err)
				}
				windowStopped(t, o, e, cfg.Cache, ai.TranscribeRoute)
			})
		}
	}
	for _, final := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsupported final=%t", final), func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
			cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeChat, func(c *docinfer.Config) {
				client, err := ai.New(e.URL(), http.DefaultClient, messages.New(messages.Options{}), ai.Options{TranscriptionMode: ai.TranscribeChat})
				if err != nil {
					t.Fatal(err)
				}
				c.Transcription.Client = client
			})
			o := runWindow(t, cfg, docinfer.Options{Final: final})
			if !docinfer.Permanent(o.Err) {
				t.Fatalf("Run: %v, want a permanent error", o.Err)
			}
			if n := len(e.Requests()); n != 0 {
				t.Errorf("%d requests, want none sent", n)
			}
			windowStopped(t, o, e, cfg.Cache, ai.TranscribeChat)
		})
	}
}

func TestRunWindowTransient(t *testing.T) {
	for _, status := range []int{408, 429, 502, 503, 504, 507, 599} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d final=%t", status, final), func(t *testing.T) {
				s := pipelinetest.SpeakerOf(ai.TranscribeRoute)
				s.Replies[win0.Clip] = aitest.ErrorReply{Status: status, Message: "later", RetryAfter: "7"}
				e := s.Serve(t)
				cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)
				o := runWindow(t, cfg, docinfer.Options{Final: final})
				apiErr, ok := errors.AsType[*ai.APIError](o.Err)
				if !ok || apiErr.Status != status {
					t.Fatalf("Run: %v, want the %d *ai.APIError", o.Err, status)
				}
				if apiErr.RetryAfter != 7*time.Second {
					t.Errorf("RetryAfter %v, want 7s", apiErr.RetryAfter)
				}
				if docinfer.Permanent(o.Err) {
					t.Errorf("Permanent(%v) is true", o.Err)
				}
				windowStopped(t, o, e, cfg.Cache, ai.TranscribeRoute)
			})
		}
	}
}

func TestRunWindowTransportFailure(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + l.Addr().String() + "/v1"
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, final := range []bool{false, true} {
		t.Run(fmt.Sprintf("final=%t", final), func(t *testing.T) {
			e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll})
			cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, func(c *docinfer.Config) {
				c.Transcription.Client = pipelinetest.NewClient(t, closed, ai.TranscribeRoute)
			})
			o := runWindow(t, cfg, docinfer.Options{Final: final})
			if _, ok := errors.AsType[*url.Error](o.Err); !ok {
				t.Fatalf("Run against a closed port: %v, want a *url.Error", o.Err)
			}
			if docinfer.Permanent(o.Err) {
				t.Errorf("Permanent(%v) is true", o.Err)
			}
			windowStopped(t, o, e, cfg.Cache, ai.TranscribeRoute)
		})
	}
}

func TestRunWindowFailed(t *testing.T) {
	cases := []struct {
		name  string
		reply aitest.Reply
	}{
		{"500", aitest.ErrorReply{Status: 500, Message: "broke"}},
		{"undecodable", aitest.RawReply{Body: []byte(`not JSON`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := pipelinetest.SpeakerOf(ai.TranscribeRoute)
			s.Replies[win0.Clip] = tc.reply
			e := s.Serve(t)
			cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)
			o := runWindow(t, cfg, docinfer.Options{})
			if o.Err == nil || docinfer.Permanent(o.Err) {
				t.Fatalf("Run: %v, want an error not permanent", o.Err)
			}
			windowStopped(t, o, e, cfg.Cache, ai.TranscribeRoute)

			cfg = pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, nil)
			o = runWindow(t, cfg, docinfer.Options{Final: true})
			pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, o, pipelinetest.SHA(win0.Clip)), docinfer.OutcomeFailed, pipelinetest.JoinedAt(t, []string{""}), []int{0}, false)
			if h := heldWindow(t, cfg.Cache, ai.TranscribeRoute, win0.Clip); h != nil {
				t.Errorf("a failed window was held: %+v", h)
			}
			pipelinetest.CheckCounts(t, o, transcriptCounts(o, 1, docinfer.TranscriptionCounts{Failed: 1, Requests: 1, Transcripts: 1}, 0, false))
		})
	}
}

func TestRunWindowIncomplete(t *testing.T) {
	s := pipelinetest.SpeakerOf(ai.TranscribeChat)
	s.Replies[win0.Clip] = aitest.ChatReply{Text: "one two", Finish: "content_filter"}
	e := s.Serve(t)
	cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeChat, nil)
	o := runWindow(t, cfg, docinfer.Options{})
	tr := pipelinetest.JoinedAt(t, []string{"one two"})
	pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, o, pipelinetest.SHA(win0.Clip)), docinfer.OutcomeIncomplete, tr, []int{0}, false)
	if h := heldWindow(t, cfg.Cache, ai.TranscribeChat, win0.Clip); h == nil || !reflect.DeepEqual(*h, docinfer.Held{Text: "one two", Incomplete: "content_filter"}) {
		t.Errorf("held %+v, want the window incomplete for content_filter", h)
	}
	pipelinetest.CheckCounts(t, o, transcriptCounts(o, 1, docinfer.TranscriptionCounts{Incomplete: 1, Requests: 1, Transcripts: 1}, 0, false))

	p := pipelinetest.NewPipeline(t, cfg)
	only := win0
	only.After = ""
	o = pipelinetest.Collect(t, p.Run(t.Context(), dispatch.NewMemoryContent(), pipelinetest.Seq(pipelinetest.WindowInput(t, nil, only)), docinfer.Options{}))
	pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, o, pipelinetest.SHA(win0.Clip)), docinfer.OutcomeIncomplete, tr, []int{0}, true)
	pipelinetest.CheckCounts(t, o, transcriptCounts(o, 1, docinfer.TranscriptionCounts{Incomplete: 1, Held: 1, Transcripts: 1}, 0, true))
}

func TestRunWindowMaxTokens(t *testing.T) {
	loop := "one two " + strings.Repeat("three four ", 30)
	cases := []struct {
		name  string
		reply string
		held  docinfer.Held
	}{
		{"partial", "one two", docinfer.Held{Text: "one two", Incomplete: "max_output_tokens"}},
		{"looping", loop, docinfer.Held{Text: "one two three four", Incomplete: "repetition"}},
		{"empty", "", docinfer.Held{Incomplete: "max_output_tokens"}},
	}
	for _, tc := range cases {
		for _, n := range []int{0, 512} {
			t.Run(fmt.Sprint(tc.name, "/", n), func(t *testing.T) {
				s := pipelinetest.SpeakerOf(ai.TranscribeChat)
				s.MaxTokens = n
				s.Replies[win0.Clip] = aitest.ChatReply{Text: tc.reply, Finish: "length", PromptTokens: 40, CompletionTokens: 512}
				e := s.Serve(t)
				cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeChat, func(c *docinfer.Config) { c.Transcription.MaxTokens = n })
				tr := pipelinetest.JoinedAt(t, []string{tc.held.Text})
				o := runWindow(t, cfg, docinfer.Options{})
				inf := pipelinetest.Transcript(t, o, pipelinetest.SHA(win0.Clip))
				pipelinetest.CheckTranscript(t, inf, docinfer.OutcomeIncomplete, tr, []int{0}, false)
				capped := docinfer.Usage{Input: 40, Output: 512}
				if inf.Usage != capped {
					t.Errorf("transcript's usage %+v, want the capped window's %+v", inf.Usage, capped)
				}
				key := docinfer.Key(cfg.Transcription.Identity(), pipelinetest.SHA(win0.Clip))
				values, err := cfg.Cache.Get(t.Context(), key)
				if err != nil {
					t.Fatal(err)
				}
				var h docinfer.Held
				if err := json.Unmarshal(values[0], &h); err != nil || !reflect.DeepEqual(h, tc.held) {
					t.Errorf("held %s (%v), want %+v", values[0], err, tc.held)
				}
				want := transcriptCounts(o, 1, docinfer.TranscriptionCounts{Incomplete: 1, Requests: 1, Transcripts: 1}, 0, false)
				want.Tokens.Transcription = &capped
				pipelinetest.CheckCounts(t, o, want)

				o = runWindow(t, cfg, docinfer.Options{})
				inf = pipelinetest.Transcript(t, o, pipelinetest.SHA(win0.Clip))
				pipelinetest.CheckTranscript(t, inf, docinfer.OutcomeIncomplete, tr, []int{0}, true)
				if inf.Usage != (docinfer.Usage{}) {
					t.Errorf("held transcript's usage %+v, want none", inf.Usage)
				}
				pipelinetest.CheckCounts(t, o, transcriptCounts(o, 1, docinfer.TranscriptionCounts{Incomplete: 1, Held: 1, Transcripts: 1}, 0, true))
			})
		}
	}
}

type openCounter struct {
	dispatch.Content
	sha256 string
	opens  atomic.Int64
}

func (c *openCounter) Open(ctx context.Context, sha256 string) (io.ReadCloser, error) {
	if sha256 == c.sha256 {
		c.opens.Add(1)
	}
	return c.Content.Open(ctx, sha256)
}

func TestRunWindowOpenedPerAttempt(t *testing.T) {
	var attempts atomic.Int64
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll, Transcriptions: func(_ context.Context, req aitest.TranscriptionRequest) aitest.Reply {
		if string(req.File) != win0.Clip {
			t.Errorf("a request for clip %q, want %q", req.File, win0.Clip)
		}
		if attempts.Add(1) == 1 {
			return aitest.ErrorReply{Status: 503, Message: "loading", RetryAfter: "0"}
		}
		return aitest.TranscriptionReply{Text: win0.Said, InputTokens: 5, OutputTokens: 2}
	}})
	cfg := pipelinetest.TranscriptionConfig(t, e, ai.TranscribeRoute, func(c *docinfer.Config) {
		client, err := ai.New(e.URL(), http.DefaultClient, completions.New(completions.Options{}),
			ai.Options{Retry: ai.RetryPolicy{MaxAttempts: 3}})
		if err != nil {
			t.Fatal(err)
		}
		c.Transcription.Client = client
	})
	only := win0
	only.After = ""
	memory := dispatch.NewMemoryContent()
	in := pipelinetest.WindowInput(t, memory, only)
	content := &openCounter{Content: memory, sha256: pipelinetest.SHA(win0.Clip)}

	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content, pipelinetest.Seq(in), docinfer.Options{}))
	pipelinetest.CheckTranscript(t, pipelinetest.Transcript(t, o, pipelinetest.SHA(win0.Clip)), docinfer.OutcomeTranscribed, pipelinetest.JoinedAt(t, []string{win0.Said}), nil, false)
	if n := attempts.Load(); n != 2 {
		t.Errorf("%d transcription requests, want 2: the 503 and its retry", n)
	}
	if n := content.opens.Load(); n != 2 {
		t.Errorf("the window's content opened %d times, want once per attempt, 2", n)
	}
}
