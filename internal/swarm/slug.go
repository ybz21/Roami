package swarm

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const maxSlugLen = 32

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidateSlug checks that s is a human-readable lowercase ASCII slug
// matching ^[a-z0-9][a-z0-9-]{0,31}$.
func ValidateSlug(s string) error {
	if !slugPattern.MatchString(s) {
		return fmt.Errorf("%w: invalid slug %q (must match ^[a-z0-9][a-z0-9-]{0,31}$)", ErrInvalid, s)
	}
	return nil
}

// NormalizeSlug converts name into a lowercase ASCII slug by folding non-[a-z0-9]
// characters into '-', trimming leading/trailing hyphens, and truncating to 32 bytes.
// Returns "" when name contains no ASCII alphanumeric characters.
func NormalizeSlug(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	lastDash := true
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 'A' && c <= 'Z' {
			c = c - 'A' + 'a'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > maxSlugLen {
		out = strings.TrimRight(out[:maxSlugLen], "-")
	}
	return out
}

// GenerateUniqueSlug produces a deterministic valid slug for name that does not
// collide with any key in used. Pure non-ASCII names fall back to "<fallbackPrefix>-1",
// "<fallbackPrefix>-2", etc., and never fall back to random sw-*/mem-* IDs.
func GenerateUniqueSlug(name, fallbackPrefix string, used map[string]bool) string {
	base := NormalizeSlug(name)
	if base != "" {
		if !used[base] {
			return base
		}
		for i := 2; ; i++ {
			cand := appendSlugSuffix(base, i)
			if !used[cand] {
				return cand
			}
		}
	}
	prefix := NormalizeSlug(fallbackPrefix)
	if prefix == "" {
		prefix = "item"
	}
	for i := 1; ; i++ {
		cand := appendSlugSuffix(prefix, i)
		if !used[cand] {
			return cand
		}
	}
}

func appendSlugSuffix(base string, n int) string {
	suffix := "-" + strconv.Itoa(n)
	limit := maxSlugLen - len(suffix)
	if limit < 1 {
		limit = 1
	}
	stem := base
	if len(stem) > limit {
		stem = strings.TrimRight(stem[:limit], "-")
		if stem == "" {
			stem = "x"
		}
	}
	return stem + suffix
}
