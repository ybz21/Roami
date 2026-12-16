package id

import (
	"regexp"
	"testing"
	"time"
)

func TestNewAtMatchesFormat(t *testing.T) {
	at := time.Date(2026, 7, 28, 11, 13, 0, 0, time.UTC)
	v := NewAt(at)
	if !Valid(v) {
		t.Fatalf("id %q 不符合 YYYY-MMDD-HHMM-rand4", v)
	}
	if v[:15] != "2026-0728-1113-" {
		t.Fatalf("id 前缀应是创建时刻，got %q", v)
	}
}

func TestValidRejectsOthers(t *testing.T) {
	for _, s := range []string{"", "swarm1", "2026-0728-1113", "2026-0728-1113-ASBD"} {
		if Valid(s) {
			t.Fatalf("不该认作 id: %q", s)
		}
	}
}

func TestUUIDIsValidV4(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		u := UUID()
		if !re.MatchString(u) {
			t.Fatalf("不是合法 v4 UUID: %q", u)
		}
		if seen[u] {
			t.Fatalf("重复: %q", u)
		}
		seen[u] = true
	}
}
