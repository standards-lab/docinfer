package pipelinetest

import (
	"net/http"
	"testing"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/go-ai"
	"github.com/standards-lab/go-ai/format/completions"
)

// NewClient returns a go-ai client of the chat completions format at baseURL, transcribing in mode.
func NewClient(t *testing.T, baseURL string, mode ai.TranscriptionMode) *ai.Client {
	t.Helper()
	c, err := ai.New(baseURL, http.DefaultClient, completions.New(completions.Options{}), ai.Options{TranscriptionMode: mode})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// NewBounds returns the bounds [docinfer.NewBounds] makes of its arguments, failing t on its error.
func NewBounds(t *testing.T, vision, transcription, extraction, embeddings int) *docinfer.Bounds {
	t.Helper()
	b, err := docinfer.NewBounds(vision, transcription, extraction, embeddings)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
