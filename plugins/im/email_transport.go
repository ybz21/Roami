package im

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

const storageEmailConfigsKey = "connector_email_configs_v1"

// EmailConfig holds per-account IMAP/SMTP connection parameters stored inside
// plugin private storage (password is masked in read responses).
type EmailConfig struct {
	AccountID    string `json:"account_id"`
	IMAPHost     string `json:"imap_host"`
	IMAPPort     int    `json:"imap_port"`
	IMAPSecurity string `json:"imap_security"` // tls | starttls | plain
	SMTPHost     string `json:"smtp_host"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPSecurity string `json:"smtp_security"` // tls | starttls | plain
	Username     string `json:"username"`
	Password     string `json:"password,omitempty"`
	Mailbox      string `json:"mailbox"`
}

func loadEmailConfigs(ctx *sdk.Ctx) (map[string]EmailConfig, error) {
	return loadJSONMap[EmailConfig](ctx, storageEmailConfigsKey)
}

func saveEmailConfigs(ctx *sdk.Ctx, cfgs map[string]EmailConfig) error {
	return saveJSONMap(ctx, storageEmailConfigsKey, cfgs)
}

// emailConfigSet configures IMAP/SMTP credentials for an email account (user-only).
func emailConfigSet(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "email-config"); err != nil {
		return nil, err
	}
	accountID := strings.TrimSpace(args["account_id"])
	if accountID == "" {
		return nil, fmt.Errorf("account_id is required")
	}
	cfgs, err := loadEmailConfigs(ctx)
	if err != nil {
		return nil, err
	}
	cur := cfgs[accountID]
	cur.AccountID = accountID
	if v := strings.TrimSpace(args["imap_host"]); v != "" {
		cur.IMAPHost = v
	}
	if v := strings.TrimSpace(args["imap_port"]); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 && p <= 65535 {
			cur.IMAPPort = p
		}
	}
	if cur.IMAPPort == 0 {
		cur.IMAPPort = 993
	}
	if v := strings.ToLower(strings.TrimSpace(args["imap_security"])); v != "" {
		cur.IMAPSecurity = v
	}
	if cur.IMAPSecurity == "" {
		cur.IMAPSecurity = "tls"
	}
	if v := strings.TrimSpace(args["smtp_host"]); v != "" {
		cur.SMTPHost = v
	}
	if v := strings.TrimSpace(args["smtp_port"]); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 && p <= 65535 {
			cur.SMTPPort = p
		}
	}
	if cur.SMTPPort == 0 {
		cur.SMTPPort = 465
	}
	if v := strings.ToLower(strings.TrimSpace(args["smtp_security"])); v != "" {
		cur.SMTPSecurity = v
	}
	if cur.SMTPSecurity == "" {
		cur.SMTPSecurity = "tls"
	}
	if v := strings.TrimSpace(args["username"]); v != "" {
		cur.Username = v
	}
	if v := args["password"]; v != "" && v != "********" {
		cur.Password = v
	}
	if v := strings.TrimSpace(args["mailbox"]); v != "" {
		cur.Mailbox = v
	}
	if cur.Mailbox == "" {
		cur.Mailbox = "INBOX"
	}
	cfgs[accountID] = cur
	if err := saveEmailConfigs(ctx, cfgs); err != nil {
		return nil, err
	}
	masked := cur
	if masked.Password != "" {
		masked.Password = "********"
	}
	return masked, nil
}

// emailConfigTest verifies IMAP connectivity and credentials with a lightweight
// LOGIN + NOOP + LOGOUT handshake (user-only).
func emailConfigTest(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "email-test"); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(args["imap_host"])
	port := 993
	if p, err := strconv.Atoi(strings.TrimSpace(args["imap_port"])); err == nil && p > 0 && p <= 65535 {
		port = p
	}
	security := strings.ToLower(strings.TrimSpace(args["imap_security"]))
	if security == "" {
		security = "tls"
	}
	username := strings.TrimSpace(args["username"])
	password := args["password"]

	if accID := strings.TrimSpace(args["account_id"]); accID != "" && (host == "" || password == "" || password == "********") {
		cfgs, _ := loadEmailConfigs(ctx)
		if saved, ok := cfgs[accID]; ok {
			if host == "" {
				host = saved.IMAPHost
			}
			if args["imap_port"] == "" && saved.IMAPPort > 0 {
				port = saved.IMAPPort
			}
			if args["imap_security"] == "" && saved.IMAPSecurity != "" {
				security = saved.IMAPSecurity
			}
			if username == "" {
				username = saved.Username
			}
			if password == "" || password == "********" {
				password = saved.Password
			}
		}
	}
	if host == "" || username == "" || password == "" {
		return nil, fmt.Errorf("imap_host, username, and password are required")
	}

	start := time.Now()
	cctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	conn, err := dialMailConn(cctx, host, port, security)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	ic := newIMAPSession(conn)
	if _, err := ic.readGreeting(); err != nil {
		return nil, fmt.Errorf("IMAP greeting failed: %w", err)
	}
	if security == "starttls" {
		if _, err := ic.cmd("STARTTLS"); err != nil {
			return nil, fmt.Errorf("IMAP STARTTLS failed: %w", err)
		}
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(cctx); err != nil {
			return nil, err
		}
		ic = newIMAPSession(tlsConn)
	}
	if _, err := ic.cmd(fmt.Sprintf("LOGIN %s %s", imapQuote(username), imapQuote(password))); err != nil {
		return nil, fmt.Errorf("IMAP login failed: %w", err)
	}
	_, _ = ic.cmd("NOOP")
	_, _ = ic.cmd("LOGOUT")

	return map[string]any{
		"ok":         true,
		"imap_ok":    true,
		"latency_ms": time.Since(start).Milliseconds(),
		"host":       host,
		"port":       port,
	}, nil
}

func dialMailConn(ctx context.Context, host string, port int, security string) (net.Conn, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d := &net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect %s failed: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(25 * time.Second))
	if security == "tls" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("TLS handshake %s failed: %w", addr, err)
		}
		return tlsConn, nil
	}
	return conn, nil
}

// pullEmailMessages fetches recent messages via IMAP4rev1 (TLS/STARTTLS/plain)
// using pure Go stdlib so zero third-party mail dependencies are required.
func pullEmailMessages(ctx *sdk.Ctx, acc ConnectorAccount, lastPullS int64, now time.Time) ([]ConnectorMessage, int64, error) {
	cfgs, err := loadEmailConfigs(ctx)
	if err != nil {
		return nil, lastPullS, err
	}
	cfg, ok := cfgs[acc.ID]
	if !ok || cfg.IMAPHost == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, lastPullS, nil
	}

	cctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	conn, err := dialMailConn(cctx, cfg.IMAPHost, cfg.IMAPPort, cfg.IMAPSecurity)
	if err != nil {
		return nil, lastPullS, err
	}
	defer conn.Close()

	ic := newIMAPSession(conn)
	if _, err := ic.readGreeting(); err != nil {
		return nil, lastPullS, err
	}
	if cfg.IMAPSecurity == "starttls" {
		if _, err := ic.cmd("STARTTLS"); err != nil {
			return nil, lastPullS, fmt.Errorf("IMAP STARTTLS failed: %w", err)
		}
		tlsConn := tls.Client(conn, &tls.Config{ServerName: cfg.IMAPHost, MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(cctx); err != nil {
			return nil, lastPullS, err
		}
		ic = newIMAPSession(tlsConn)
	}
	if _, err := ic.cmd(fmt.Sprintf("LOGIN %s %s", imapQuote(cfg.Username), imapQuote(cfg.Password))); err != nil {
		return nil, lastPullS, fmt.Errorf("IMAP login failed: %w", err)
	}
	mailbox := cfg.Mailbox
	if mailbox == "" {
		mailbox = "INBOX"
	}
	if _, err := ic.cmd("SELECT " + imapQuote(mailbox)); err != nil {
		return nil, lastPullS, fmt.Errorf("IMAP select %s failed: %w", mailbox, err)
	}

	since := now.Add(-24 * time.Hour)
	if lastPullS > 0 {
		since = time.Unix(lastPullS, 0).Add(-10 * time.Minute)
	}
	searchLines, err := ic.cmd("SEARCH SINCE " + since.UTC().Format("02-Jan-2006"))
	if err != nil {
		return nil, lastPullS, err
	}
	seqs := parseIMAPSearchIDs(searchLines)
	if len(seqs) > 30 {
		seqs = seqs[len(seqs)-30:]
	}

	var out []ConnectorMessage
	for _, seq := range seqs {
		rawMsg, err := ic.fetchRFC822(seq)
		if err != nil || len(rawMsg) == 0 {
			continue
		}
		if parsed, ok := parseRFC822ToMessage(acc, cfg.Username, seq, rawMsg); ok {
			out = append(out, parsed)
		}
	}
	_, _ = ic.cmd("LOGOUT")
	return out, now.Unix(), nil
}

// deliverEmailSMTP sends an outbound email via SMTP (TLS 465, STARTTLS 587, or plain for local tests)
// and returns the RFC 5322 Message-ID as a verifiable delivery receipt.
func deliverEmailSMTP(ctx *sdk.Ctx, acc ConnectorAccount, toAddr, subject, text, idemKey string) (string, string, error) {
	cfgs, err := loadEmailConfigs(ctx)
	if err != nil {
		return "", "", err
	}
	cfg, ok := cfgs[acc.ID]
	if !ok || cfg.SMTPHost == "" || cfg.Username == "" || cfg.Password == "" {
		return "", "", fmt.Errorf("邮箱 %s 未配置 SMTP 发信参数", acc.Name)
	}
	if !strings.Contains(toAddr, "@") {
		return "", "", fmt.Errorf("无效收件邮箱地址 %q", toAddr)
	}
	if subject == "" {
		subject = "Re: Roami 消息回复"
	}

	cctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	conn, err := dialMailConn(cctx, cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPSecurity)
	if err != nil {
		return "", "smtp", err
	}
	client, err := smtp.NewClient(conn, cfg.SMTPHost)
	if err != nil {
		conn.Close()
		return "", "smtp", err
	}
	defer client.Close()

	if cfg.SMTPSecurity == "starttls" {
		if err := client.StartTLS(&tls.Config{ServerName: cfg.SMTPHost, MinVersion: tls.VersionTLS12}); err != nil {
			return "", "smtp", fmt.Errorf("SMTP STARTTLS failed: %w", err)
		}
	}
	if okAuth, _ := client.Extension("AUTH"); okAuth {
		auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.SMTPHost)
		if err := client.Auth(auth); err != nil {
			return "", "smtp", fmt.Errorf("SMTP auth failed: %w", err)
		}
	}
	if err := client.Mail(cfg.Username); err != nil {
		return "", "smtp", err
	}
	if err := client.Rcpt(toAddr); err != nil {
		return "", "smtp", err
	}
	wc, err := client.Data()
	if err != nil {
		return "", "smtp", err
	}
	msgID := fmt.Sprintf("<%s@roami.local>", idemKey)
	encodedSubj := mime.QEncoding.Encode("utf-8", subject)
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: %s\r\n", cfg.Username)
	fmt.Fprintf(&buf, "To: %s\r\n", toAddr)
	fmt.Fprintf(&buf, "Subject: %s\r\n", encodedSubj)
	fmt.Fprintf(&buf, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	fmt.Fprintf(&buf, "Message-ID: %s\r\n", msgID)
	fmt.Fprintf(&buf, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&buf, "Content-Type: text/plain; charset=utf-8\r\n\r\n")
	buf.WriteString(text)
	if _, err := wc.Write(buf.Bytes()); err != nil {
		wc.Close()
		return "", "smtp", err
	}
	if err := wc.Close(); err != nil {
		return "", "smtp", err
	}
	_ = client.Quit()
	return msgID, "smtp", nil
}

// ── minimal RFC 3501 IMAP helper ──

type imapSession struct {
	w   io.Writer
	r   *bufio.Reader
	seq int
}

func newIMAPSession(conn net.Conn) *imapSession {
	return &imapSession{w: conn, r: bufio.NewReader(conn)}
}

func (s *imapSession) readGreeting() (string, error) {
	line, err := s.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(line, "* OK") {
		return "", fmt.Errorf("unexpected IMAP greeting: %s", strings.TrimSpace(line))
	}
	return line, nil
}

func (s *imapSession) cmd(command string) ([]string, error) {
	s.seq++
	tag := fmt.Sprintf("A%04d", s.seq)
	if _, err := fmt.Fprintf(s.w, "%s %s\r\n", tag, command); err != nil {
		return nil, err
	}
	var lines []string
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(trimmed, tag+" ") {
			if strings.HasPrefix(trimmed, tag+" OK") {
				return lines, nil
			}
			return lines, fmt.Errorf("IMAP command rejected: %s", trimmed)
		}
		lines = append(lines, trimmed)
	}
}

func (s *imapSession) fetchRFC822(seqNum string) ([]byte, error) {
	s.seq++
	tag := fmt.Sprintf("A%04d", s.seq)
	if _, err := fmt.Fprintf(s.w, "%s FETCH %s (BODY.PEEK[])\r\n", tag, seqNum); err != nil {
		return nil, err
	}
	var payload []byte
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(trimmed, tag+" ") {
			if strings.HasPrefix(trimmed, tag+" OK") {
				return payload, nil
			}
			return nil, fmt.Errorf("IMAP FETCH failed: %s", trimmed)
		}
		if idx := strings.LastIndex(trimmed, "{"); idx >= 0 && strings.HasSuffix(trimmed, "}") {
			n, err := strconv.Atoi(trimmed[idx+1 : len(trimmed)-1])
			if err == nil && n > 0 && n <= 2<<20 {
				buf := make([]byte, n)
				if _, err := io.ReadFull(s.r, buf); err != nil {
					return nil, err
				}
				payload = buf
			}
		}
	}
}

func imapQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func parseIMAPSearchIDs(lines []string) []string {
	var ids []string
	for _, line := range lines {
		if !strings.HasPrefix(line, "* SEARCH") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "* SEARCH"))
		ids = append(ids, fields...)
	}
	return ids
}

func parseRFC822ToMessage(acc ConnectorAccount, selfAddr, seq string, raw []byte) (ConnectorMessage, bool) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return ConnectorMessage{}, false
	}
	dec := new(mime.WordDecoder)
	decodeHeader := func(v string) string {
		if out, err := dec.DecodeHeader(v); err == nil {
			return out
		}
		return v
	}
	subject := strings.TrimSpace(decodeHeader(msg.Header.Get("Subject")))
	fromRaw := msg.Header.Get("From")
	senderID, senderName := fromRaw, fromRaw
	if addr, err := mail.ParseAddress(fromRaw); err == nil {
		senderID = addr.Address
		senderName = decodeHeader(addr.Name)
		if senderName == "" {
			senderName = addr.Address
		}
	}
	bodyBytes, _ := io.ReadAll(io.LimitReader(msg.Body, 64<<10))
	enc := strings.ToLower(strings.TrimSpace(msg.Header.Get("Content-Transfer-Encoding")))
	switch enc {
	case "base64":
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(bodyBytes))); err == nil {
			bodyBytes = decoded
		}
	case "quoted-printable":
		if decoded, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(bodyBytes))); err == nil {
			bodyBytes = decoded
		}
	}
	body := strings.TrimSpace(string(bodyBytes))
	if subject != "" && body != "" {
		body = fmt.Sprintf("主题：%s\n%s", subject, body)
	} else if subject != "" {
		body = "主题：" + subject
	}
	msgID := strings.TrimSpace(msg.Header.Get("Message-ID"))
	if msgID == "" {
		msgID = fmt.Sprintf("imap_%s_%s", acc.ID, seq)
	}
	tsMs := time.Now().UnixMilli()
	if dt, err := msg.Header.Date(); err == nil {
		tsMs = dt.UnixMilli()
	}
	dir := "inbound"
	if strings.EqualFold(senderID, selfAddr) {
		dir = "outbound"
	}
	return ConnectorMessage{
		ID:          msgID,
		AccountID:   acc.ID,
		Platform:    "email",
		ChatID:      senderID,
		ChatName:    subject,
		ChatType:    "p2p",
		SenderID:    senderID,
		SenderName:  senderName,
		Direction:   dir,
		Text:        body,
		ReadState:   "unread",
		CreatedAtMs: tsMs,
	}, true
}
