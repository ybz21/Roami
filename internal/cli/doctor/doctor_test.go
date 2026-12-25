package doctor

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestDoctorJSONAndTable(t *testing.T) {
	probes := Probes{
		Executors: func() ExecutorsHealth {
			return ExecutorsHealth{Default: "codex", Installed: []string{"claude", "codex"}}
		},
		ModelGateway: func() ModelGatewayHealth { return ModelGatewayHealth{Reachable: true, EnabledModels: 4} },
		Connectors: func() ConnectorsHealth {
			return ConnectorsHealth{Total: 2, Enabled: 1, Platforms: []string{"dingtalk", "feishu"}}
		},
		Devices: func() DevicesHealth { return DevicesHealth{ADBAvailable: true} },
	}
	var out, errOut bytes.Buffer
	if code := RunWith(probes, []string{"--json"}, &out, &errOut); code != 0 {
		t.Fatalf("json exit=%d err=%s", code, errOut.String())
	}
	var report Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Executors.Default != "codex" || !report.ModelGateway.Reachable || report.ModelGateway.EnabledModels != 4 || report.Connectors.Enabled != 1 || !report.Devices.ADBAvailable {
		t.Fatalf("unexpected report: %+v", report)
	}
	out.Reset()
	if code := RunWith(probes, nil, &out, &errOut); code != 0 {
		t.Fatalf("table exit=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "model-gateway") || !strings.Contains(out.String(), "enabledModels=4") {
		t.Fatalf("unexpected table output: %s", out.String())
	}
}
