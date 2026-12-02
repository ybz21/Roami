package agentproviders

import (
	"encoding/json"
	"testing"
)

func TestSourceModelDetailDoesNotInferUnknownsOrExposeUnboundedData(t *testing.T) {
	var raw sourceModelWire
	if err := json.Unmarshal([]byte(`{"id":"m","name":"provider-credential","context_length":-1,"top_provider":{"max_completion_tokens":100000001},"supported_parameters":[],"architecture":{"input_modalities":["image","image","unexpected"]},"pricing":{"prompt":"NaN","completion":"-1"}}`), &raw); err != nil {
		t.Fatal(err)
	}
	row := raw.detail("m", "provider-credential")
	if row.Name != "" || row.Context != 0 || row.Output != 0 || row.InputPrice != nil || row.OutputPrice != nil || row.Tools == nil || *row.Tools || len(row.InputModalities) != 1 {
		t.Fatalf("invalid metadata projected: %+v", row)
	}
	row = (sourceModelWire{}).detail("unknown", "")
	if row.Tools != nil || row.Reasoning != nil || row.InputPrice != nil {
		t.Fatal("unknown metadata inferred")
	}
}

func TestSourceModelLlamaCppContextUsesTheServingSlot(t *testing.T) {
	for _, test := range []struct {
		name string
		wire string
		want int
	}{
		{"serving slot", `{"id":"local","owned_by":"llamacpp","meta":{"n_ctx":8192,"n_ctx_train":262144}}`, 8192},
		{"explicit context", `{"id":"local","owned_by":"llamacpp","context_length":16384,"meta":{"n_ctx":8192}}`, 16384},
		{"older llama.cpp", `{"id":"local","owned_by":"llamacpp","meta":{"n_ctx_train":262144}}`, 0},
		{"unexpected metadata", `{"id":"local","owned_by":"other","meta":{"n_ctx":"unknown"}}`, 0},
		{"invalid slot", `{"id":"local","owned_by":"llamacpp","meta":{"n_ctx":100000001}}`, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			var source sourceModelWire
			if err := json.Unmarshal([]byte(test.wire), &source); err != nil {
				t.Fatal(err)
			}
			if got := source.detail("local", "").Context; got != test.want {
				t.Fatalf("context window = %d, want %d", got, test.want)
			}
		})
	}
}
