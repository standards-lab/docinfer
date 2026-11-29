package pipelinetest

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/join"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
)

// TranscriptionModel, TranscriptionServed, and TranscriptionLang are the transcription model
// every test pipeline requests, its served name, and its language.
const (
	TranscriptionModel  = "transcription-model"
	TranscriptionServed = "org/transcription-1"
	TranscriptionLang   = "en"
)

// AudioPart is a recording inside a run's input, and AudioStage the stage that outputs its
// windows.
var (
	AudioPart = dispatch.Part{ID: "/talk.mp3", Name: "talk.mp3", Size: 4096, SHA256: strings.Repeat("d", 64),
		Parent: "/", Depth: 1, Where: "talk.mp3"}
	AudioStage = dispatch.Identity{Name: "audio", Version: "1", Config: "a0"}
)

// Said0 is what the first window says.
const Said0 = "one two three four five six seven"

// Win is a window of [AudioPart]: its index, its clip, what it says, its seams, and its media
// type, audio/wav when empty.
type Win struct {
	Index         int
	Clip          string
	Said          string
	Before, After string
	MediaType     string
}

// WindowInput returns the input of w, its clip put into content when content isn't nil.
func WindowInput(t *testing.T, content *dispatch.MemoryContent, w Win) docinfer.Input {
	t.Helper()
	if content != nil {
		if err := content.Put(t.Context(), SHA(w.Clip), strings.NewReader(w.Clip)); err != nil {
			t.Fatal(err)
		}
	}
	mediaType := w.MediaType
	if mediaType == "" {
		mediaType = "audio/wav"
	}
	meta := map[string]string{dispatch.MetaWindow: strconv.Itoa(w.Index)}
	if w.Before != "" {
		meta[dispatch.MetaSeamBefore] = w.Before
	}
	if w.After != "" {
		meta[dispatch.MetaSeamAfter] = w.After
	}
	return docinfer.Input{Event: dispatch.Event{
		Part:   AudioPart,
		Stage:  AudioStage,
		Output: &dispatch.Output{Kind: dispatch.AudioOutput, Name: "window", MediaType: mediaType, Meta: meta, SHA256: SHA(w.Clip)},
	}}
}

// Speaker serves the transcription of each window's clip: Replies' reply for a clip it holds,
// after Gate when it isn't nil, or what the window says. In chat mode, it checks each request is
// capped at MaxTokens and records its body in Bodies when Bodies isn't nil.
type Speaker struct {
	mode      ai.TranscriptionMode
	said      map[string]string
	Replies   map[string]aitest.Reply
	Gate      *aitest.Gate
	MaxTokens int
	Bodies    *Bodies
}

// SpeakerOf returns a [Speaker] in mode of windows.
func SpeakerOf(mode ai.TranscriptionMode, windows ...Win) *Speaker {
	s := &Speaker{mode: mode, said: map[string]string{}, Replies: map[string]aitest.Reply{}}
	for _, w := range windows {
		s.said[w.Clip] = w.Said
	}
	return s
}

func (s *Speaker) reply(ctx context.Context, t *testing.T, clip string) aitest.Reply {
	if s.Gate != nil {
		if err := s.Gate.Wait(ctx); err != nil {
			return aitest.ErrorReply{Status: 503, Message: err.Error()}
		}
	}
	if r, ok := s.Replies[clip]; ok {
		return r
	}
	text, ok := s.said[clip]
	if !ok {
		t.Errorf("a request for clip %q, which no window says", clip)
	}
	if s.mode == ai.TranscribeChat {
		return aitest.ChatReply{Text: text, PromptTokens: 5, CompletionTokens: 2}
	}
	return aitest.TranscriptionReply{Text: text, InputTokens: 5, OutputTokens: 2}
}

// Serve serves s's transcriptions, and embeddings, on a test endpoint.
func (s *Speaker) Serve(t *testing.T) *aitest.Endpoint {
	t.Helper()
	routes := aitest.Routes{Embeddings: EmbedAll}
	if s.mode == ai.TranscribeChat {
		routes.ChatCompletions = func(ctx context.Context, req aitest.ChatRequest) aitest.Reply {
			if req.Model != TranscriptionModel || len(req.Messages) != 1 || len(req.Messages[0].Audio) != 1 {
				t.Errorf("chat request of model %q, %d messages; want %s and one clip", req.Model, len(req.Messages), TranscriptionModel)
				return aitest.ErrorReply{Status: 418, Message: "not a transcription"}
			}
			m := req.Messages[0]
			if m.Text != ai.TranscriptionInstruction(TranscriptionLang) || m.Audio[0].Format != "wav" {
				t.Errorf("chat transcription of text %q, format %q; want the instruction and wav", m.Text, m.Audio[0].Format)
			}
			if req.MaxTokens != s.MaxTokens {
				t.Errorf("chat transcription capped at %d tokens, want %d", req.MaxTokens, s.MaxTokens)
			}
			if s.Bodies != nil {
				s.Bodies.Record(t, req)
			}
			return s.reply(ctx, t, string(m.Audio[0].Data))
		}
	} else {
		routes.Transcriptions = func(ctx context.Context, req aitest.TranscriptionRequest) aitest.Reply {
			if req.Model != TranscriptionModel || req.Language != TranscriptionLang || req.Prompt != "" ||
				(req.FileName != "window.wav" && req.FileName != "window.mp3") {
				t.Errorf("transcription of model %q, language %q, prompt %q, file %q; want %s, %s, none, window.wav or .mp3",
					req.Model, req.Language, req.Prompt, req.FileName, TranscriptionModel, TranscriptionLang)
			}
			return s.reply(ctx, t, string(req.File))
		}
	}
	return aitest.Serve(t, routes)
}

// TranscriptionConfig returns a configuration over e that transcribes in mode, with edit, when it
// isn't nil, applied to it.
func TranscriptionConfig(t *testing.T, e *aitest.Endpoint, mode ai.TranscriptionMode, edit func(*docinfer.Config)) docinfer.Config {
	t.Helper()
	return RunConfig(t, e, func(c *docinfer.Config) {
		c.Transcription = &docinfer.Transcription{
			Client: NewClient(t, e.URL(), mode), Model: TranscriptionModel, Served: TranscriptionServed, Language: TranscriptionLang,
		}
		if edit != nil {
			edit(c)
		}
	})
}

// JoinedAt returns the transcript [join.Join] makes of texts at seams, failing t on its error.
func JoinedAt(t *testing.T, texts []string, seams ...float64) join.Transcript {
	t.Helper()
	tr, err := join.Join(texts, seams, join.Request{WordsPerSecond: 3})
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// Transcript returns o's one inference, failing t unless it is [AudioPart]'s transcription of
// contents.
func Transcript(t *testing.T, o Outcome, contents ...string) docinfer.Inference {
	t.Helper()
	if o.Err != nil {
		t.Fatalf("Run: %v", o.Err)
	}
	if len(o.Inferences) != 1 {
		t.Fatalf("%d inferences, want 1", len(o.Inferences))
	}
	inf := o.Inferences[0]
	if inf.Capability != docinfer.CapabilityTranscription || inf.Part != AudioPart.ID || !slices.Equal(inf.ContentSHA256, contents) {
		t.Errorf("inference of capability %q, part %q, contents %v; want the transcript of %v", inf.Capability, inf.Part, inf.ContentSHA256, contents)
	}
	return inf
}

// CheckTranscript fails t unless inf is the transcript tr, with outcome, failed windows, and
// held.
func CheckTranscript(t *testing.T, inf docinfer.Inference, outcome docinfer.Outcome, tr join.Transcript, failed []int, held bool) {
	t.Helper()
	text := tr.Text()
	if inf.Outcome != outcome || inf.Text != text || !slices.Equal(inf.Failed, failed) || inf.Held != held ||
		!reflect.DeepEqual(inf.Seams, tr.Seams) || inf.Reason != "" {
		t.Errorf("transcript %+v\nwant %s, text %q, seams %+v, failed %v, held %t", inf, outcome, text, tr.Seams, failed, held)
	}
	if want := SHA(text); text != "" && inf.TextSHA256 != want || text == "" && inf.TextSHA256 != "" {
		t.Errorf("transcript's text SHA-256 %q, want its text's", inf.TextSHA256)
	}
}
