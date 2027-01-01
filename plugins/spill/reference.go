package spill

import (
	"encoding/json"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Reference identifies a completed spill. SizeBytes excludes internal raw headers.
type Reference struct {
	ID          string `json:"id"`
	SizeBytes   int64  `json:"size_bytes"`
	Format      Format `json:"format"`
	DownloadURL string `json:"download_url,omitempty"`
}

type spilledResult struct {
	Spill Reference `json:"spill"`
}

// Advertise the alternate response only on tools/list. The SDK still validates
// the handler against its original schema before the middleware stores the result.
func advertiseSpill(list *mcp.ListToolsResult) error {
	ref, err := jsonschema.For[spilledResult](nil)
	if err != nil {
		return err
	}
	for i, t := range list.Tools {
		if t.OutputSchema == nil {
			continue
		}
		original, ok := t.OutputSchema.(*jsonschema.Schema)
		if !ok {
			b, err := json.Marshal(t.OutputSchema)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(b, &original); err != nil {
				return fmt.Errorf("tool %s output schema: %w", t.Name, err)
			}
		}
		if original == nil {
			return fmt.Errorf("tool %s has an empty output schema", t.Name)
		}
		// Keep local #/$defs/... and #/definitions/... references at the root.
		inline := *original
		union := &jsonschema.Schema{
			ID: inline.ID, Schema: inline.Schema, Defs: inline.Defs, Definitions: inline.Definitions,
			AnyOf: []*jsonschema.Schema{&inline, ref},
		}
		if inline.Type == "object" {
			union.Type = "object"
		}
		inline.ID, inline.Schema, inline.Defs, inline.Definitions = "", "", nil, nil
		tool := *t
		tool.OutputSchema = union
		list.Tools[i] = &tool
	}
	return nil
}
