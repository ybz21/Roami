// Package id 生成 Roami 的可读实例 id：`YYYY-MMDD-HHMM-<rand4>`（如 2026-0728-1113-asbd）。
package id

import (
	"crypto/rand"
	"fmt"
	"regexp"
	"time"
)

const charset = "abcdefghijklmnopqrstuvwxyz0123456789"

var re = regexp.MustCompile(`^[0-9]{4}-[0-9]{4}-[0-9]{4}-[a-z0-9]{4}$`)

// NewAt 用给定时刻生成 id（调用方通常传 rt.Now，测试可注入固定时钟）。
func NewAt(now time.Time) string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err == nil {
		for i := range b {
			b[i] = charset[int(b[i])%len(charset)]
		}
	} else {
		for i := range b {
			b[i] = 'a'
		}
	}
	return now.Format("2006-0102-1504") + "-" + string(b)
}

// New 用当前时刻生成 id。
func New() string { return NewAt(time.Now()) }

// Valid 判断字符串是否本格式的 id。
func Valid(s string) bool { return re.MatchString(s) }

// UUID 生成一个 v4 UUID。
func UUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
