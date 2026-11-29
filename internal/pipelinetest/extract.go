package pipelinetest

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/aitest"
	"github.com/standards-lab/go-ai/protocol"
)

// ExtractModel, ExtractServed, ExtractTokens, ExtractWindow, ExtractPrompt, and ExtractName are
// the extraction model every test pipeline requests, its served name, its token cap, its window
// in runes, and the extract's prompt and name.
const (
	ExtractModel  = "extraction-model"
	ExtractServed = "org/extraction-1"
	ExtractTokens = 200
	ExtractWindow = 4000
	ExtractPrompt = "Extract the total."
	ExtractName   = "invoice_total"
)

// ExtractSchema is the extract's schema, TheExtract the extract, and ExtractPieces the streamed
// pieces of its reply.
var (
	ExtractSchema = jsontext.Value(`{"type":"object","properties":{"total":{"type":"number"}},"required":["total"],"additionalProperties":false}`)
	TheExtract    = docinfer.Extract{Name: ExtractName, Prompt: ExtractPrompt, Schema: ExtractSchema}
	ExtractPieces = []string{`{"total"`, `: 12`, `.5`, `}`}
)

// ExtractConfig returns a configuration over e that extracts, with edit, when it isn't nil, applied
// to it.
func ExtractConfig(t *testing.T, e *aitest.Endpoint, edit func(*docinfer.Config)) docinfer.Config {
	t.Helper()
	return RunConfig(t, e, func(c *docinfer.Config) {
		c.Extraction = &docinfer.Extraction{
			Client: NewClient(t, e.URL(), ai.TranscribeRoute), Model: ExtractModel, Served: ExtractServed, MaxTokens: ExtractTokens,
			Reasoning: protocol.ReasoningEffortLow, WindowRunes: ExtractWindow,
		}
		if edit != nil {
			edit(c)
		}
	})
}

// Extracting returns the options of a run that extracts [TheExtract] from each text.
func Extracting(final bool) docinfer.Options {
	return docinfer.Options{Extract: new(TheExtract), Final: final}
}

// CheckExtractRequest fails t unless req is the streamed, schema-bound extraction request of text.
func CheckExtractRequest(t *testing.T, req aitest.ChatRequest, text string) {
	t.Helper()
	if !req.Stream || req.Model != ExtractModel || req.MaxTokens != ExtractTokens || req.ReasoningEffort != "low" ||
		req.SchemaName != ExtractName {
		t.Errorf("request: stream %t, model %q, max tokens %d, effort %q, schema %q; want streamed, %q, %d, low, %q",
			req.Stream, req.Model, req.MaxTokens, req.ReasoningEffort, req.SchemaName, ExtractModel, ExtractTokens, ExtractName)
	}
	var body struct {
		ResponseFormat struct {
			Type       string `json:"type"`
			JSONSchema struct {
				Strict bool            `json:"strict"`
				Schema json.RawMessage `json:"schema"`
			} `json:"json_schema"`
		} `json:"response_format"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		t.Fatalf("the request's body: %v", err)
	}
	f := body.ResponseFormat
	var schema bytes.Buffer
	if err := json.Compact(&schema, f.JSONSchema.Schema); err != nil || f.Type != "json_schema" || !f.JSONSchema.Strict ||
		schema.String() != string(ExtractSchema) {
		t.Errorf("response_format: type %q, strict %t, schema %s; want a strict json_schema of %s",
			f.Type, f.JSONSchema.Strict, f.JSONSchema.Schema, ExtractSchema)
	}
	if len(req.Messages) != 2 {
		t.Fatalf("request of %d messages, want the prompt's and the text's", len(req.Messages))
	}
	if m := req.Messages[0]; m.Role != "system" || m.Text != ExtractPrompt {
		t.Errorf("first message: role %q, text %q; want system, the prompt", m.Role, m.Text)
	}
	if m := req.Messages[1]; m.Role != "user" || m.Text != text {
		t.Errorf("second message: role %q, text %q; want user, %q", m.Role, m.Text, text)
	}
}

// Extractions returns o's extraction inferences, in order.
func Extractions(o Outcome) []docinfer.Inference {
	var out []docinfer.Inference
	for _, inf := range o.Inferences {
		if inf.Capability == docinfer.CapabilityExtraction {
			out = append(out, inf)
		}
	}
	return out
}

// Deltas returns the deltas of o's progress, failing t on progress of any text but text.
func Deltas(t *testing.T, o Outcome, text string) []string {
	t.Helper()
	var out []string
	for _, p := range o.Progress {
		if p.ContentSHA256 != SHA(text) {
			t.Errorf("progress of text %s, want %s", p.ContentSHA256, SHA(text))
		}
		out = append(out, p.Delta)
	}
	return out
}

// ChatRequests returns the number of chat completions requests e received.
func ChatRequests(e *aitest.Endpoint) int {
	n := 0
	for _, r := range e.Requests() {
		if strings.HasSuffix(r.Path, "/chat/completions") {
			n++
		}
	}
	return n
}

// CheckExtractionCounts fails t unless o's extraction counts are xc and its extraction tokens usage.
func CheckExtractionCounts(t *testing.T, o Outcome, xc docinfer.ExtractionCounts, usage docinfer.Usage) {
	t.Helper()
	if o.Counts == nil || o.Counts.Extraction == nil || o.Counts.Tokens.Extraction == nil {
		t.Fatalf("counts %+v, want extraction counts", o.Counts)
	}
	if *o.Counts.Extraction != xc || *o.Counts.Tokens.Extraction != usage {
		t.Errorf("extraction counts %+v, tokens %+v; want %+v, %+v", *o.Counts.Extraction, *o.Counts.Tokens.Extraction, xc, usage)
	}
}
