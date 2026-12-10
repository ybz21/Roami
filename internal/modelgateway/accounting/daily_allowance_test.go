package accounting

import (
	"testing"
	"time"
)

func TestDailyAllowanceReflectsSettledGatewayChargesAndReset(t *testing.T) {
	ledger := newLedger(t)
	unlimited, err := ledger.DailyAllowance()
	if err != nil || unlimited.Limit != nil {
		t.Fatalf("expected no cap by default: %+v %v", unlimited, err)
	}
	limit := 10.0
	config := testConfiguration(&limit)
	config.Timezone = "Asia/Shanghai"
	if err := ledger.Configure(config); err != nil {
		t.Fatal(err)
	}
	call, err := ledger.Admit("worker", "fixture", "", "", CallAttribution{AgentKind: "pi"})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := ledger.DailyAllowance()
	if err != nil || pending.Remaining != nil || pending.ResetsAt != time.Date(2026, 10, 29, 16, 0, 0, 0, time.UTC).Unix() {
		t.Fatalf("expected pending balance and accounting timezone reset: %+v %v", pending, err)
	}
	if err := ledger.Settle(call, &Usage{Input: 1_000_000}, 200, "", false); err != nil {
		t.Fatal(err)
	}
	settled, err := ledger.DailyAllowance()
	if err != nil || settled.Remaining == nil || *settled.Remaining != 8 || settled.Limit == nil || *settled.Limit != 10 {
		t.Fatalf("expected shared settled allowance: %+v %v", settled, err)
	}
}
