package pipelinetest

import (
	"encoding/json"
	"encoding/json/jsontext"
	"sync"
	"testing"

	"github.com/standards-lab/go-ai/aitest"
)

// Sampling is a Native of sampling members.
var Sampling = jsontext.Value(`{"temperature":0.2,"top_k":64}`)

// Bodies records the chat requests' bodies, member by member.
type Bodies struct {
	mu   sync.Mutex
	seen []map[string]jsontext.Value
}

// Record records req's body.
func (b *Bodies) Record(t *testing.T, req aitest.ChatRequest) {
	t.Helper()
	var members map[string]jsontext.Value
	if err := json.Unmarshal(req.Body, &members); err != nil {
		t.Errorf("the request's body: %v", err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seen = append(b.seen, members)
}

// One returns the one body recorded, failing t unless there is exactly one.
func (b *Bodies) One(t *testing.T) map[string]jsontext.Value {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.seen) != 1 {
		t.Fatalf("%d chat requests, want 1", len(b.seen))
	}
	return b.seen[0]
}

// CheckSampling fails t unless body carries [Sampling]'s members when native is set, and none of
// them when it is empty.
func CheckSampling(t *testing.T, body map[string]jsontext.Value, native jsontext.Value) {
	t.Helper()
	if len(native) == 0 {
		for _, name := range []string{"temperature", "top_k"} {
			if v, ok := body[name]; ok {
				t.Errorf("the request sent %s %s, with no Native", name, v)
			}
		}
		return
	}
	if string(body["temperature"]) != "0.2" || string(body["top_k"]) != "64" {
		t.Errorf("the request's temperature %s and top_k %s; want Native's 0.2 and 64", body["temperature"], body["top_k"])
	}
}
