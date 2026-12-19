package swarm

import (
	"database/sql"
	"errors"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MentionAll targets every active non-retired member except the sender.
	MentionAll = "all"
	// MentionHuman signals that human attention or decision is requested.
	MentionHuman = "human"
	// DefaultMaxMentionHops bounds automatic member-to-member @mention bounces.
	DefaultMaxMentionHops = 5
)

// ParsedMentions captures resolved @mention tokens and member IDs to wake up.
type ParsedMentions struct {
	// Tokens contains deduplicated target member IDs plus optional "all" / "human".
	Tokens []string
	// WakeupMemberIDs contains deduplicated active member IDs to wake (never includes sender).
	WakeupMemberIDs []string
	// MentionsAll reports whether @all or @所有人 appeared in the message body.
	MentionsAll bool
	// MentionsHuman reports whether @human or @人类 appeared in the message body.
	MentionsHuman bool
}

type mentionCandidate struct {
	label     string
	token     string
	memberID  string
	isAll     bool
	isHuman   bool
	priority  int // higher wins when lengths tie (real member name > alias)
	asciiTail bool
}

// ParseMentions scans body for @member, @Main, @all, @所有人, @human, and @人类 mentions.
// Member names are matched longest-first (case-insensitive) ignoring trailing punctuation.
// Self-mentions by authorMemberID are never added to WakeupMemberIDs.
func ParseMentions(body string, members []Member, authorMemberID string) ParsedMentions {
	var res ParsedMentions
	if !strings.ContainsRune(body, '@') {
		return res
	}

	active := make([]Member, 0, len(members))
	var mainMember *Member
	hasExplicitMainName := false
	for i := range members {
		m := members[i]
		if m.Retired {
			continue
		}
		active = append(active, m)
		if strings.EqualFold(strings.TrimSpace(m.Name), "main") {
			hasExplicitMainName = true
		}
		if m.Role == RoleMain && mainMember == nil {
			mCopy := m
			mainMember = &mCopy
		}
	}

	candidates := make([]mentionCandidate, 0, len(active)+5)
	for _, m := range active {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			continue
		}
		candidates = append(candidates, mentionCandidate{
			label:     name,
			token:     m.ID,
			memberID:  m.ID,
			priority:  2,
			asciiTail: endsWithASCIIWord(name),
		})
	}
	if !hasExplicitMainName && mainMember != nil {
		candidates = append(candidates, mentionCandidate{
			label:     "Main",
			token:     mainMember.ID,
			memberID:  mainMember.ID,
			priority:  1,
			asciiTail: true,
		})
	}
	candidates = append(candidates,
		mentionCandidate{label: "all", token: MentionAll, isAll: true, priority: 1, asciiTail: true},
		mentionCandidate{label: "所有人", token: MentionAll, isAll: true, priority: 1, asciiTail: false},
		mentionCandidate{label: "human", token: MentionHuman, isHuman: true, priority: 1, asciiTail: true},
		mentionCandidate{label: "人类", token: MentionHuman, isHuman: true, priority: 1, asciiTail: false},
	)

	// Longest match first so "@X维护Pro" beats "@X维护" and explicit member names beat aliases.
	sort.Slice(candidates, func(i, j int) bool {
		li := utf8.RuneCountInString(candidates[i].label)
		lj := utf8.RuneCountInString(candidates[j].label)
		if li != lj {
			return li > lj
		}
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority > candidates[j].priority
		}
		return candidates[i].label < candidates[j].label
	})

	authorMemberID = strings.TrimSpace(authorMemberID)
	seenToken := make(map[string]struct{})
	seenWake := make(map[string]struct{})
	addToken := func(tok string) {
		if tok == "" {
			return
		}
		if _, ok := seenToken[tok]; !ok {
			seenToken[tok] = struct{}{}
			res.Tokens = append(res.Tokens, tok)
		}
	}
	addWake := func(id string) {
		if id == "" || id == authorMemberID {
			return
		}
		if _, ok := seenWake[id]; !ok {
			seenWake[id] = struct{}{}
			res.WakeupMemberIDs = append(res.WakeupMemberIDs, id)
		}
	}

	for i := 0; i < len(body); {
		if body[i] != '@' {
			_, w := utf8.DecodeRuneInString(body[i:])
			i += w
			continue
		}
		// Skip email-like patterns such as user@domain.com while still matching CJK-adjacent "@成员".
		if i > 0 {
			prev, _ := utf8.DecodeLastRuneInString(body[:i])
			if isEmailLocalRune(prev) {
				i++
				continue
			}
		}

		rest := body[i+1:]
		matched := false
		for _, cand := range candidates {
			consumed, ok := matchMentionPrefix(rest, cand.label, cand.asciiTail)
			if !ok {
				continue
			}
			switch {
			case cand.isAll:
				res.MentionsAll = true
				addToken(MentionAll)
				for _, m := range active {
					addWake(m.ID)
				}
			case cand.isHuman:
				res.MentionsHuman = true
				addToken(MentionHuman)
			default:
				if cand.memberID != authorMemberID {
					addToken(cand.token)
					addWake(cand.memberID)
				}
			}
			i += 1 + consumed
			matched = true
			break
		}
		if !matched {
			i++
		}
	}

	return res
}

func matchMentionPrefix(rest, target string, asciiTail bool) (int, bool) {
	if len(rest) == 0 || len(target) == 0 {
		return 0, false
	}
	rIdx, tIdx := 0, 0
	for tIdx < len(target) {
		if rIdx >= len(rest) {
			return 0, false
		}
		rr, rw := utf8.DecodeRuneInString(rest[rIdx:])
		tr, tw := utf8.DecodeRuneInString(target[tIdx:])
		if unicode.ToLower(rr) != unicode.ToLower(tr) {
			return 0, false
		}
		rIdx += rw
		tIdx += tw
	}
	if asciiTail && rIdx < len(rest) {
		next, _ := utf8.DecodeRuneInString(rest[rIdx:])
		if isASCIIWordRune(next) {
			return 0, false
		}
	}
	return rIdx, true
}

func endsWithASCIIWord(s string) bool {
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	return isASCIIWordRune(r)
}

func isASCIIWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
}

func isEmailLocalRune(r rune) bool {
	return isASCIIWordRune(r) || r == '.' || r == '-' || r == '+'
}

func mentionsMember(mentions []string, memberID string) bool {
	for _, tok := range mentions {
		if tok == MentionAll || tok == memberID {
			return true
		}
	}
	return false
}

// shouldDeliverMessageToMember decides whether a persisted message should be pushed to memberID's terminal.
func shouldDeliverMessageToMember(msg Message, memberID string, maxHops int) bool {
	if memberID == "" || msg.AuthorMemberID == memberID {
		return false
	}
	if maxHops > 0 && msg.HopCount >= maxHops {
		return false
	}
	switch msg.Kind {
	case MsgDirect, MsgCron:
		return msg.RecipientMemberID == memberID
	case MsgGroup:
		return mentionsMember(msg.Mentions, memberID)
	default:
		return false
	}
}

// latestConversationHop returns the hop_count of the most recent conversational or cron
// message relevant to authorMemberID so member-to-member replies increment hop_count
// continuously across both group @mentions and direct messages.
// Human messages, direct Cron messages, and system group cron messages mentioning the
// member have hop_count=0, naturally resetting the counter.
func latestConversationHop(db *InstanceDB, authorMemberID, recipientMemberID string) (int, error) {
	var hop int
	var err error
	authorQuoted := `"` + authorMemberID + `"`
	if recipientMemberID != "" {
		err = db.db.QueryRow(
			`SELECT hop_count FROM messages
			 WHERE (kind = 'group' AND (
			         author_kind = 'human'
			         OR (author_kind = 'system' AND hop_count = 0 AND (
			              instr(mentions_json, ?) > 0
			              OR instr(mentions_json, '"all"') > 0
			         ))
			         OR (hop_count > 0 AND (
			              author_member_id = ?
			              OR author_member_id = ?
			              OR instr(mentions_json, ?) > 0
			              OR instr(mentions_json, '"all"') > 0
			         ))
			       ))
			    OR (kind = 'cron' AND recipient_member_id = ?)
			    OR (kind = 'direct' AND (
			         recipient_member_id = ?
			         OR (author_member_id = ? AND recipient_member_id = ?)
			       ))
			 ORDER BY id DESC
			 LIMIT 1`,
			authorQuoted,
			authorMemberID, recipientMemberID, authorQuoted,
			authorMemberID,
			authorMemberID, authorMemberID, recipientMemberID,
		).Scan(&hop)
	} else {
		err = db.db.QueryRow(
			`SELECT hop_count FROM messages
			 WHERE (kind = 'group' AND (
			         author_kind = 'human'
			         OR (author_kind = 'system' AND hop_count = 0 AND (
			              instr(mentions_json, ?) > 0
			              OR instr(mentions_json, '"all"') > 0
			         ))
			         OR hop_count > 0
			       ))
			    OR (kind = 'cron' AND recipient_member_id = ?)
			    OR (kind = 'direct' AND recipient_member_id = ?)
			 ORDER BY id DESC
			 LIMIT 1`,
			authorQuoted, authorMemberID, authorMemberID,
		).Scan(&hop)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return hop, err
}
