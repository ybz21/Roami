package agent

import "testing"

func TestMCodeInvocationAllowsOnlyLiteralBinaryAndSingleModel(t *testing.T) {
	for _, tc := range []struct{ command, binary, model string }{
		{"mcode", "mcode", ""},
		{"mcode -m MiniMax/M2", "mcode", "MiniMax/M2"},
		{`'/opt/cli path/minimax-code' --model="custom_provider:fixture/fixture"`, "/opt/cli path/minimax-code", "custom_provider:fixture/fixture"},
	} {
		bin, model, err := MCodeInvocation(tc.command)
		if err != nil || bin != tc.binary || model != tc.model {
			t.Fatalf("%q parsed as %q %q: %v", tc.command, bin, model, err)
		}
	}
	for _, invalid := range []string{
		"", "./mcode", "mcode --session=other", "mcode --profile work", "mcode --model", "mcode --model --bunny",
		"mcode --model foo --model bar", "mcode exec", "mcode; touch nowhere",
		`mcode --model "$(printf injected)"`, `'/opt/shell;command' --model foo`,
	} {
		if _, _, err := MCodeInvocation(invalid); err == nil {
			t.Errorf("accepted invalid launch %q", invalid)
		}
	}
}
