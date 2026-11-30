package docinfer_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/docinfer/chunk"
	"github.com/standards-lab/docinfer/internal/pipelinetest"
	"github.com/standards-lab/docproc/dispatch"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
)

const countedText = "One two three four five.\n\nSix seven eight nine ten eleven twelve.\n\n" +
	"Thirteen fourteen fifteen. Sixteen seventeen eighteen nineteen twenty twenty-one twenty-two."

type tokenizeRequests struct {
	mu    sync.Mutex
	seen  []aitest.TokenizeRequest
	reply func(aitest.TokenizeRequest) aitest.Reply
}

func (r *tokenizeRequests) route(_ context.Context, req aitest.TokenizeRequest) aitest.Reply {
	r.mu.Lock()
	r.seen = append(r.seen, req)
	r.mu.Unlock()
	return r.reply(req)
}

func (r *tokenizeRequests) all() []aitest.TokenizeRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]aitest.TokenizeRequest(nil), r.seen...)
}

func wordTokens(prompt string) int { return 2 + len(strings.Fields(prompt)) }

func countByWords(req aitest.TokenizeRequest) aitest.Reply {
	return aitest.TokenizeReply{Count: wordTokens(req.Prompt)}
}

func tokenizeConfig(t *testing.T, e *aitest.Endpoint, bound int) docinfer.Config {
	t.Helper()
	client := profiledClient(t, e.URL(), conventions(passage, queryPrefix))
	return pipelinetest.RunConfig(t, e, func(c *docinfer.Config) {
		c.Embeddings.Client = client
		c.Chunker.Bound = bound
		c.Chunker.Count = func(ctx context.Context, text string) (int, error) {
			tokens, err := client.Tokenize(ctx, &ai.TokenizeRequest{Model: pipelinetest.EmbeddingModel, Text: text, InputType: ai.InputDocument})
			if err != nil {
				return 0, err
			}
			return tokens.Count, nil
		}
	})
}

func TestRunChunksByTheHostsCount(t *testing.T) {
	var embeds embedRequests
	counts := tokenizeRequests{reply: countByWords}
	e := aitest.Serve(t, aitest.Routes{Embeddings: embeds.route, Tokenize: counts.route})
	const bound = 10
	cfg := tokenizeConfig(t, e, bound)
	content := dispatch.NewMemoryContent()
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content,
		pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, countedText)), docinfer.Options{}))
	if o.Err != nil {
		t.Fatalf("Run: %v", o.Err)
	}
	asked := counts.all()
	if len(asked) == 0 {
		t.Fatal("Run asked the tokenize route for no count")
	}
	for _, req := range asked {
		if req.Model != pipelinetest.EmbeddingModel || !req.AddSpecialTokens || !strings.HasPrefix(req.Prompt, "passage: ") {
			t.Errorf("a tokenize request %+v, want the embeddings model, special tokens, and the document prefix", req)
		}
	}
	chunks := o.Chunks()
	if len(chunks) < 2 {
		t.Fatalf("%d chunks, want the text cut by its count", len(chunks))
	}
	embedded := map[string]bool{}
	for _, req := range embeds.all() {
		for _, in := range req.Input {
			embedded[in] = true
		}
	}
	for _, c := range chunks {
		if n := wordTokens("passage: " + c.Chunk.Text); n > bound {
			t.Errorf("chunk %q measures %d tokens, over the bound %d", c.Chunk.Text, n, bound)
		}
		if c.Chunk.Vector == "" || !embedded["passage: "+c.Chunk.Text] {
			t.Errorf("chunk %q wasn't embedded", c.Chunk.Text)
		}
		if countedText[c.Chunk.Span.Start:c.Chunk.Span.End] != c.Chunk.Text {
			t.Errorf("chunk %q isn't its span's text", c.Chunk.Text)
		}
	}
}

func TestRunChunkCountFailure(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		final     bool
		permanent bool
	}{
		{"transient", http.StatusServiceUnavailable, false, false},
		{"permanent", http.StatusUnauthorized, false, true},
		{"refused", http.StatusBadRequest, false, true},
		{"failed on the last delivery", http.StatusInternalServerError, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var embeds embedRequests
			counts := tokenizeRequests{reply: func(aitest.TokenizeRequest) aitest.Reply {
				return aitest.ErrorReply{Status: tc.status, Message: "no count"}
			}}
			e := aitest.Serve(t, aitest.Routes{Embeddings: embeds.route, Tokenize: counts.route})
			cfg := tokenizeConfig(t, e, 10)
			content := dispatch.NewMemoryContent()
			o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content,
				pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, countedText)), docinfer.Options{Final: tc.final}))
			apiErr, ok := errors.AsType[*ai.APIError](o.Err)
			if !ok || apiErr.Status != tc.status || !strings.Contains(o.Err.Error(), "chunk part") {
				t.Fatalf("Run: %v, want the count's %d, wrapped as the part's chunking", o.Err, tc.status)
			}
			if got := docinfer.Permanent(o.Err); got != tc.permanent {
				t.Errorf("Permanent = %t, want %t", got, tc.permanent)
			}
			if len(o.Chunks()) != 0 || len(embeds.all()) != 0 {
				t.Errorf("%d chunks yielded and %d embeddings asked, want none", len(o.Chunks()), len(embeds.all()))
			}
		})
	}
}

func TestRunBoundBelowACharacter(t *testing.T) {
	counts := tokenizeRequests{reply: countByWords}
	e := aitest.Serve(t, aitest.Routes{Embeddings: pipelinetest.EmbedAll, Tokenize: counts.route})
	cfg := tokenizeConfig(t, e, 3)
	content := dispatch.NewMemoryContent()
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content,
		pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, countedText)), docinfer.Options{}))
	if !errors.Is(o.Err, chunk.ErrRequest) || !docinfer.Permanent(o.Err) {
		t.Errorf("Run with every character over the bound: %v, Permanent %t; want chunk.ErrRequest, permanent", o.Err, docinfer.Permanent(o.Err))
	}
}

func columnText(lines int) string {
	var b strings.Builder
	for i := range lines {
		b.WriteString("Left " + strings.Repeat(" ", 900+13*i) + "middle " + strings.Repeat(" ", 2628) + "right\n")
	}
	return b.String()
}

func TestRunChunksWithinTheRunes(t *testing.T) {
	text := columnText(12)
	if spaces := float64(strings.Count(text, " ")) / float64(len(text)); spaces < 0.97 {
		t.Fatalf("the text is %.3f spaces, want at least 0.97", spaces)
	}
	const bound, limit = 480, 4096
	if n := wordTokens("passage: " + text); n > bound {
		t.Fatalf("the text measures %d tokens, want it within the bound", n)
	}
	var embeds embedRequests
	refuseLong := func(ctx context.Context, req aitest.EmbeddingRequest) aitest.Reply {
		for _, in := range req.Input {
			if n := utf8.RuneCountInString(in); n > limit {
				return aitest.ErrorReply{Status: http.StatusBadRequest, Message: fmt.Sprintf("%d characters, more than %d", n, limit)}
			}
		}
		return embeds.route(ctx, req)
	}
	counts := tokenizeRequests{reply: countByWords}
	e := aitest.Serve(t, aitest.Routes{Embeddings: refuseLong, Tokenize: counts.route})
	cfg := tokenizeConfig(t, e, bound)
	cfg.Chunker.Runes = limit - utf8.RuneCountInString(passage.Prefix)
	content := dispatch.NewMemoryContent()
	o := pipelinetest.Collect(t, pipelinetest.NewPipeline(t, cfg).Run(t.Context(), content,
		pipelinetest.Seq(pipelinetest.OutputInput(t, content, pipelinetest.ChildPart, dispatch.TextOutput, text)), docinfer.Options{}))
	if o.Err != nil {
		t.Fatalf("Run: %v", o.Err)
	}
	chunks := o.Chunks()
	if len(chunks) < 2 {
		t.Fatalf("%d chunks, want the text cut by its runes", len(chunks))
	}
	embedded := map[string]bool{}
	for _, req := range embeds.all() {
		for _, in := range req.Input {
			embedded[in] = true
		}
	}
	for _, c := range chunks {
		if n := utf8.RuneCountInString(c.Chunk.Text); n > cfg.Chunker.Runes {
			t.Errorf("a chunk holds %d runes, over the bound %d", n, cfg.Chunker.Runes)
		}
		if c.Chunk.Vector == "" || !embedded["passage: "+c.Chunk.Text] {
			t.Errorf("chunk at %v wasn't embedded", c.Chunk.Span)
		}
		if text[c.Chunk.Span.Start:c.Chunk.Span.End] != c.Chunk.Text {
			t.Errorf("chunk at %v isn't its span's text", c.Chunk.Span)
		}
	}
}
