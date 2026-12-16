package agentproviders

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// SourceModelDetail contains advertised properties, never inferred capabilities.
type SourceModelDetail struct {
	ID               string   `json:"id"`
	Name             string   `json:"name,omitempty"`
	Context          int      `json:"context,omitempty"`
	Output           int      `json:"output,omitempty"`
	InputModalities  []string `json:"inputModalities,omitempty"`
	OutputModalities []string `json:"outputModalities,omitempty"`
	StructuredOutput *bool    `json:"structuredOutput,omitempty"`
	Tools            *bool    `json:"tools,omitempty"`
	Reasoning        *bool    `json:"reasoning,omitempty"`
	InputPrice       *float64 `json:"inputPrice,omitempty"`
	OutputPrice      *float64 `json:"outputPrice,omitempty"`
	Description      string   `json:"-"`
	Created          int64    `json:"-"`
	HuggingFaceID    *string  `json:"-"`
	Tokenizer        *string  `json:"-"`
	InstructType     *string  `json:"-"`
	ProviderContext  int      `json:"-"`
	IsModerated      bool     `json:"-"`
	Parameters       []string `json:"-"`
}

type sourceModelWire struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  json.RawMessage `json:"description"`
	Created      json.RawMessage `json:"created"`
	HuggingFace  json.RawMessage `json:"hugging_face_id"`
	Context      int             `json:"context_length"`
	OwnedBy      json.RawMessage `json:"owned_by"`
	Metadata     json.RawMessage `json:"meta"`
	Parameters   []string        `json:"supported_parameters"`
	Architecture struct {
		Input        []string        `json:"input_modalities"`
		Output       []string        `json:"output_modalities"`
		Tokenizer    json.RawMessage `json:"tokenizer"`
		InstructType json.RawMessage `json:"instruct_type"`
	} `json:"architecture"`
	TopProvider struct {
		Output    int             `json:"max_completion_tokens"`
		Context   json.RawMessage `json:"context_length"`
		Moderated json.RawMessage `json:"is_moderated"`
	} `json:"top_provider"`
	Pricing struct {
		Input  string `json:"prompt"`
		Output string `json:"completion"`
	} `json:"pricing"`
}

func (m sourceModelWire) detail(id, secret string) SourceModelDetail {
	row := SourceModelDetail{ID: id}
	safeString := func(raw json.RawMessage, limit int) *string {
		var value *string
		if json.Unmarshal(raw, &value) != nil || value == nil || len(*value) > limit ||
			strings.ContainsRune(*value, 0) || strings.Contains(*value, "{env:") ||
			strings.Contains(*value, "{file:") || secret != "" && strings.Contains(*value, secret) {
			return nil
		}
		return value
	}
	if description := safeString(m.Description, 4096); description != nil {
		row.Description = *description
	}
	row.HuggingFaceID = safeString(m.HuggingFace, 200)
	row.Tokenizer = safeString(m.Architecture.Tokenizer, 80)
	row.InstructType = safeString(m.Architecture.InstructType, 80)
	_ = json.Unmarshal(m.Created, &row.Created)
	_ = json.Unmarshal(m.TopProvider.Context, &row.ProviderContext)
	_ = json.Unmarshal(m.TopProvider.Moderated, &row.IsModerated)
	row.Created = max(0, row.Created)
	if row.ProviderContext < 0 || row.ProviderContext > 100000000 {
		row.ProviderContext = 0
	}
	if len(m.Name) <= 200 && !strings.ContainsAny(m.Name, "\r\n\x00") && (secret == "" || !strings.Contains(m.Name, secret)) {
		row.Name = m.Name
	}
	if m.Context > 0 && m.Context <= 100000000 {
		row.Context = m.Context
	} else if string(m.OwnedBy) == `"llamacpp"` {
		var metadata struct {
			SlotContext int `json:"n_ctx"`
		}
		if err := json.Unmarshal(m.Metadata, &metadata); err == nil && metadata.SlotContext > 0 && metadata.SlotContext <= 100000000 {
			row.Context = metadata.SlotContext
		}
	}
	if m.TopProvider.Output > 0 && m.TopProvider.Output <= 100000000 {
		row.Output = m.TopProvider.Output
	}
	modalities := func(values []string) []string {
		out := []string{}
		for _, allowed := range []string{"text", "image", "audio", "video", "file"} {
			for _, v := range values {
				if v == allowed {
					out = append(out, v)
					break
				}
			}
		}
		return out
	}
	row.InputModalities, row.OutputModalities = modalities(m.Architecture.Input), modalities(m.Architecture.Output)
	if m.Parameters != nil {
		tools, reasoning, structured := false, false, false
		for _, p := range m.Parameters {
			if len(row.Parameters) < 128 && safeParameterName(p) && (secret == "" || !strings.Contains(p, secret)) {
				row.Parameters = append(row.Parameters, p)
			}
			tools = tools || p == "tools"
			structured = structured || p == "structured_outputs"
			reasoning = reasoning || p == "reasoning" || p == "reasoning_effort" || p == "include_reasoning"
		}
		row.Tools, row.Reasoning, row.StructuredOutput = &tools, &reasoning, &structured
	}
	price := func(raw string) *float64 {
		v, err := strconv.ParseFloat(raw, 64)
		v *= 1000000
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100000000 {
			return nil
		}
		return &v
	}
	row.InputPrice, row.OutputPrice = price(m.Pricing.Input), price(m.Pricing.Output)
	return row
}

func safeParameterName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}
