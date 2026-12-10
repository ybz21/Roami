package agent

import "testing"

func TestMCodeModelConfiguration(t *testing.T) {
	if !Describe(Get("mcode")).Models || Describe(Get("antigravity")).Models {
		t.Fatal("wrong native model configuration capability")
	}
}

func TestIsMCodeCommandWithEnvOptions(t *testing.T) {
	for _, input := range []string{
		"env -i HOME=/home/user PATH=/usr/bin /opt/mcode",
		"env -u FOO -- /opt/mcode",
		"env -iuFOO -C /work -- /opt/mcode",
		"env --ignore-environment --unset=FOO --chdir=/work -- /opt/mcode",
		"env -0 mcode",
		"env --null minimax-code",
		`env -S 'HOME="/home/my user" "/opt/bin dir/mcode" --model test'`,
		`env --split-string='-i nohup -- /opt/minimax-code' --model test`,
		`exec -- command -- nohup -- /usr/bin/env -i PATH=/usr/bin /opt/mco\de`,
		`exec -l -a "agent worker" command -p -- mcode`,
		`env --ignore-signal=PIPE -- /opt/mcode`,
	} {
		if !IsMCodeCommand(input) {
			t.Errorf("missed MCode launch %q", input)
		}
	}
	for _, input := range []string{
		"env -u mcode -- codex",
		"env --chdir=/opt/mcode codex",
		"env --split-string='printf %s' mcode",
		"env -u mcode",
		"nohup echo mcode",
		"command -v mcode",
		"codex --model mcode",
		"Discuss mcode",
	} {
		if IsMCodeCommand(input) {
			t.Errorf("mistook %q for an MCode launch", input)
		}
	}
}

func TestIsMCodeCommandWithCombinedShellOptions(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    bool
	}{
		{"exec -la worker /opt/mcode", true},
		{"exec -ca worker /opt/mcode", true},
		{"exec -cl /opt/mcode", true},
		{"exec -laworker -- /opt/minimax-code", true},
		{"exec -a -- /opt/mcode", true},
		{"command -pp /opt/mcode", true},
		{"command -pp -p -- /opt/mcode", true},
		{"exec -la mcode /opt/codex", false},
		{"exec -lamcode /opt/codex", false},
		{"exec -la mcode", false},
		{"exec -x /opt/mcode", false},
		{"command -pv /opt/mcode", false},
		{"command -pV /opt/mcode", false},
		{"command -pp echo /opt/mcode", false},
	} {
		if got := IsMCodeCommand(tc.command); got != tc.want {
			t.Errorf("IsMCodeCommand(%q) = %t, want %t", tc.command, got, tc.want)
		}
	}
}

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
