package pipelinetest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/standards-lab/docinfer"
	"github.com/standards-lab/go-ai"
)

// GoldenKey is a cache key pinned for an identity and a content SHA-256.
type GoldenKey struct {
	Identity docinfer.Identity `json:"identity"`
	Content  string            `json:"content"`
	Key      string            `json:"key"`
}

// GoldenKeys are the identities and contents whose keys the golden file pins.
var GoldenKeys = []GoldenKey{
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityVision, Model: "gpt-4.1-mini",
			Settings: `{"request":"1","prompt":"Describe the image.","max_tokens":1024,"effort":"low"}`,
		},
		Content: SHA("an image"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityTranscription, Model: "whisper-1",
			Settings: `{"request":"1","mode":"route","prompt":"","language":"en"}`,
		},
		Content: SHA("a window"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityExtraction, Model: "gpt-4.1",
			Settings: `{"request":"1","name":"invoice","prompt_sha256":"` + SHA("prompt") + `","schema_sha256":"` +
				SHA("schema") + `","max_tokens":4096,"effort":"medium"}`,
		},
		Content: SHA("a source text"),
	},
	{
		Identity: docinfer.Identity{Capability: docinfer.CapabilityEmbeddings, Model: "text-embedding-3-small"},
		Content:  SHA("a chunk's text"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityVision, Model: "gpt-4.1-mini",
			Settings: `{"request":"1","prompt":"Describe the image.","max_tokens":1024,"effort":"low",` +
				`"native":{"temperature":0.2,"top_k":64,"top_p":0.95}}`,
		},
		Content: SHA("an image"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityExtraction, Model: "gpt-4.1",
			Settings: `{"request":"1","name":"invoice","prompt_sha256":"` + SHA("prompt") + `","schema_sha256":"` +
				SHA("schema") + `","max_tokens":4096,"effort":"medium","native":{"temperature":0}}`,
		},
		Content: SHA("a source text"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityEmbeddings, Model: "intfloat/multilingual-e5-large",
			Settings: `{"request":"1","input_type":"document","prefix":"passage: "}`,
		},
		Content: SHA("a chunk's text"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityChunk, Model: "intfloat/multilingual-e5-large",
			Settings: `{"version":"2","bound":512,"model":"intfloat/multilingual-e5-large"}`,
		},
		Content: SHA("a source text"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityVision, Model: "gpt-4.1-mini",
			Settings: `{"request":"2","prompt":"Describe the image.","max_tokens":1024,"effort":"low","max_pixels":0}`,
		},
		Content: SHA("an image"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityExtraction, Model: "gpt-4.1",
			Settings: `{"request":"2","name":"invoice","prompt_sha256":"` + SHA("prompt") + `","schema_sha256":"` +
				SHA("schema") + `","max_tokens":4096,"effort":"medium"}`,
		},
		Content: SHA("a source text"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityVision, Model: "gpt-4.1-mini",
			Settings: `{"request":"2","prompt":"Describe the image.","max_tokens":1024,"effort":"low",` +
				`"max_pixels":2580480,"native":{"temperature":0.2,"top_k":64,"top_p":0.95}}`,
		},
		Content: SHA("an image"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityExtraction, Model: "gpt-4.1",
			Settings: `{"request":"2","name":"invoice","prompt_sha256":"` + SHA("prompt") + `","schema_sha256":"` +
				SHA("schema") + `","max_tokens":4096,"effort":"medium","native":{"temperature":0}}`,
		},
		Content: SHA("a source text"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityChunk, Model: "intfloat/multilingual-e5-large",
			Settings: `{"version":"2","bound":480,"runes":8183,"model":"intfloat/multilingual-e5-large"}`,
		},
		Content: SHA("a source text"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityTranscription, Model: "whisper-1",
			Settings: `{"request":"2","mode":"route","prompt":"","language":"en","max_tokens":0}`,
		},
		Content: SHA("a window"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityTranscription, Model: "google/gemma-4-E4B-it",
			Settings: `{"request":"2","mode":"chat","prompt":"","language":"","max_tokens":512,"native":{"temperature":0}}`,
		},
		Content: SHA("a window"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityTranscription, Model: "whisper-1",
			Settings: `{"request":"3","mode":"route","prompt":"","language":"en","max_tokens":0}`,
		},
		Content: SHA("a window"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityTranscription, Model: "google/gemma-4-E4B-it",
			Settings: `{"request":"3","mode":"chat","prompt":"","language":"","max_tokens":512,"native":{"temperature":0}}`,
		},
		Content: SHA("a window"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityExtraction, Model: "gpt-4.1",
			Settings: `{"request":"2","combine":"1","name":"invoice","prompt_sha256":"` + SHA("prompt") +
				`","schema_sha256":"` + SHA("schema") + `","max_tokens":4096,"effort":"medium"}`,
		},
		Content: SHA("the combined replies"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityTranscription, Model: "whisper-1",
			Settings: `{"request":"4","mode":"route","prompt":"","instruction":` + Instruction("en") +
				`,"language":"en","max_tokens":0}`,
		},
		Content: SHA("a window"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityTranscription, Model: "google/gemma-4-E4B-it",
			Settings: `{"request":"4","mode":"chat","prompt":"","instruction":` + Instruction("") +
				`,"language":"","max_tokens":512,"native":{"temperature":0}}`,
		},
		Content: SHA("a window"),
	},
	{
		Identity: docinfer.Identity{
			Capability: docinfer.CapabilityTranscription, Model: "google/gemma-4-E4B-it",
			Settings: `{"request":"4","mode":"chat","prompt":"Names: Ada.","language":"English","max_tokens":512}`,
		},
		Content: SHA("a window"),
	},
}

// Instruction returns ai.TranscriptionInstruction(language) as a JSON string, as a transcription
// identity's settings hold it.
func Instruction(language string) string {
	b, err := json.Marshal(ai.TranscriptionInstruction(language))
	if err != nil {
		panic(err)
	}
	return string(b)
}

// SHA returns the hex SHA-256 of s.
func SHA(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
