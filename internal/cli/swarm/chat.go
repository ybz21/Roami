package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"time"
)

type chatPage struct {
	SwarmID  string     `json:"swarmId"`
	Posts    []chatPost `json:"posts"`
	HasMore  bool       `json:"hasMore"`
	OldestID int64      `json:"oldestId"`
	LatestID int64      `json:"latestId"`
}

type chatPost struct {
	ID                int64  `json:"id"`
	Author            string `json:"author"`
	AuthorKind        string `json:"authorKind"`
	Kind              string `json:"kind"`
	ReplyTo           *int64 `json:"replyTo"`
	RecipientMemberID string `json:"recipientMemberId"`
	CreatedMS         int64  `json:"createdMs"`
	Text              string `json:"text"`
}

func chatQuery(options commandOptions) (url.Values, error) {
	if options.value("after") != "" && options.value("before") != "" {
		return nil, fmt.Errorf("--after and --before cannot be combined")
	}
	if options.value("before") != "" && options.switches["follow"] {
		return nil, fmt.Errorf("--before and --follow cannot be combined")
	}
	query := url.Values{}
	for _, name := range []string{"after", "before", "limit"} {
		if options.value(name) == "" {
			continue
		}
		value, err := strconv.ParseInt(options.value(name), 10, 64)
		if err != nil || value < 1 {
			return nil, fmt.Errorf("--%s must be a positive integer", name)
		}
		if name == "limit" && value > 100 {
			return nil, fmt.Errorf("--limit must be 1..100")
		}
		query.Set(name, strconv.FormatInt(value, 10))
	}
	return query, nil
}

func readChatPage(ctx context.Context, client *runtimeClient, path string, query url.Values) (chatPage, json.RawMessage, error) {
	endpoint := path + "/posts"
	if len(query) != 0 {
		endpoint += "?" + query.Encode()
	}
	var page chatPage
	raw, err := client.request(ctx, "GET", endpoint, nil)
	if err == nil {
		err = responseData(raw, &page)
	}
	return page, raw, err
}

func runChat(ctx context.Context, client *runtimeClient, path string, query url.Values, follow bool, w io.Writer, jsonOutput bool) error {
	if follow {
		return followChat(ctx, client, path, query, w, jsonOutput)
	}
	page, raw, err := readChatPage(ctx, client, path, query)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(w, raw)
	}
	if err := renderChat(w, page.Posts); err != nil {
		return err
	}
	if page.HasMore && query.Has("after") {
		_, err = fmt.Fprintf(w, "\n--after %d\n", page.LatestID)
	} else if page.HasMore {
		_, err = fmt.Fprintf(w, "\n--before %d\n", page.OldestID)
	}
	return err
}

func renderChat(w io.Writer, posts []chatPost) error {
	for _, post := range posts {
		author := post.Author
		switch post.Author {
		case "human":
			author = "你"
		case "main":
			author = "Roami Main"
		}
		detail := ""
		if post.Kind != "" && post.Kind != "progress" {
			detail = " / " + post.Kind
		}
		if post.ReplyTo != nil {
			detail += fmt.Sprintf(" / 回复 #%d", *post.ReplyTo)
		}
		stamp := time.UnixMilli(post.CreatedMS).Local().Format("01-02 15:04:05")
		if _, err := fmt.Fprintf(w, "\n#%d %s %s%s\n%s\n", post.ID, stamp, line(author), detail, post.Text); err != nil {
			return err
		}
	}
	return nil
}

func followChat(ctx context.Context, client *runtimeClient, path string, query url.Values, w io.Writer, jsonOutput bool) error {
	initial, _, err := readSnapshot(ctx, client, path)
	if err != nil {
		return err
	}
	first := true
	var lastPostID int64
	if afterRaw := query.Get("after"); afterRaw != "" {
		if parsed, parseErr := strconv.ParseInt(afterRaw, 10, 64); parseErr == nil {
			lastPostID = parsed
		}
	}
	emitPost := func(sequence int64, post chatPost) error {
		if post.ID <= lastPostID {
			return nil
		}
		if jsonOutput {
			if err := writeJSON(w, map[string]any{"kind": "swarm.message", "id": sequence, "data": post}); err != nil {
				return err
			}
		} else if err := renderChat(w, []chatPost{post}); err != nil {
			return err
		}
		lastPostID = post.ID
		query.Set("after", strconv.FormatInt(lastPostID, 10))
		return nil
	}
	drain := func(sequence int64) error {
		catchUp := query.Has("after")
		for {
			page, _, err := readChatPage(ctx, client, path, query)
			if err != nil {
				return err
			}
			if jsonOutput {
				if first {
					if err := writeJSON(w, map[string]any{"kind": "swarm.chat", "id": sequence, "data": page}); err != nil {
						return err
					}
					if page.LatestID > lastPostID {
						lastPostID = page.LatestID
					}
				} else {
					for _, post := range page.Posts {
						if err := emitPost(sequence, post); err != nil {
							return err
						}
					}
				}
			} else {
				unseen := page.Posts
				if !first {
					unseen = make([]chatPost, 0, len(page.Posts))
					for _, post := range page.Posts {
						if post.ID > lastPostID {
							unseen = append(unseen, post)
						}
					}
				}
				if err := renderChat(w, unseen); err != nil {
					return err
				}
				if page.LatestID > lastPostID {
					lastPostID = page.LatestID
				}
			}
			first = false
			if lastPostID != 0 {
				query.Set("after", strconv.FormatInt(lastPostID, 10))
			}
			if !catchUp || !page.HasMore || page.LatestID == 0 {
				return nil
			}
		}
	}
	if err := drain(initial.Sequence); err != nil {
		return err
	}
	return followStreamEvents(
		ctx,
		client,
		path,
		initial,
		func(_ snapshot, event snapshotEvent) error {
			return drain(event.ID)
		},
		func(msg messageEvent) error {
			return emitPost(msg.Sequence, msg.Post)
		},
	)
}
