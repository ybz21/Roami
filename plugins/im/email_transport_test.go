package im

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

func startMockIMAPServer(t *testing.T, rawRFC822 string) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock imap: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				fmt.Fprintf(c, "* OK Mock IMAP ready\r\n")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					parts := strings.Fields(strings.TrimSpace(line))
					if len(parts) < 2 {
						continue
					}
					tag, cmd := parts[0], strings.ToUpper(parts[1])
					switch cmd {
					case "LOGIN", "SELECT":
						fmt.Fprintf(c, "%s OK %s completed\r\n", tag, cmd)
					case "SEARCH":
						fmt.Fprintf(c, "* SEARCH 1\r\n%s OK SEARCH completed\r\n", tag)
					case "FETCH":
						fmt.Fprintf(c, "* 1 FETCH (BODY[] {%d}\r\n%s)\r\n%s OK FETCH completed\r\n", len(rawRFC822), rawRFC822, tag)
					case "LOGOUT":
						fmt.Fprintf(c, "* BYE\r\n%s OK LOGOUT\r\n", tag)
						return
					default:
						fmt.Fprintf(c, "%s OK\r\n", tag)
					}
				}
			}(conn)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func startMockSMTPServer(t *testing.T) (string, int, func() string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock smtp: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	var mu sync.Mutex
	var captured strings.Builder

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				fmt.Fprintf(c, "220 mock-smtp ready\r\n")
				inData := false
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if inData {
						if strings.TrimRight(line, "\r\n") == "." {
							inData = false
							fmt.Fprintf(c, "250 OK queued\r\n")
							continue
						}
						mu.Lock()
						captured.WriteString(line)
						mu.Unlock()
						continue
					}
					upper := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
						fmt.Fprintf(c, "250-mock-smtp\r\n250 OK\r\n")
					case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
						fmt.Fprintf(c, "250 OK\r\n")
					case strings.HasPrefix(upper, "DATA"):
						inData = true
						fmt.Fprintf(c, "354 End data with <CR><LF>.<CR><LF>\r\n")
					case strings.HasPrefix(upper, "QUIT"):
						fmt.Fprintf(c, "221 Bye\r\n")
						return
					default:
						fmt.Fprintf(c, "250 OK\r\n")
					}
				}
			}(conn)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port, func() string {
		mu.Lock()
		defer mu.Unlock()
		return captured.String()
	}
}

func TestEmailIMAPSyncAndSMTPSend(t *testing.T) {
	ctx := newTestCtx(t)
	ctx.Actor = "web:ui"

	rawEmail := "From: CFO <cfo@company.com>\r\n" +
		"To: dev@company.com\r\n" +
		"Subject: Q4 Budget Approval\r\n" +
		"Message-ID: <imap-msg-1@company.com>\r\n" +
		"Date: Fri, 25 Dec 2026 10:00:00 +0800\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"Please confirm the Q4 cloud budget."

	imapHost, imapPort := startMockIMAPServer(t, rawEmail)
	smtpHost, smtpPort, getSMTPBody := startMockSMTPServer(t)

	// 1. Add email account
	accAny, err := accountsSave(ctx, map[string]string{
		"platform":    "email",
		"name":        "公司工作邮箱",
		"user_id":     "dev@company.com",
		"connected":   "true",
		"send_policy": "confirm",
	})
	if err != nil {
		t.Fatalf("accountsSave email: %v", err)
	}
	acc := accAny.(ConnectorAccount)

	// 2. CLI actor must be rejected from email-config
	if _, err := emailConfigSet(&sdk.Ctx{Actor: "cli:ai"}, map[string]string{"account_id": acc.ID}); err == nil {
		t.Fatalf("expected email-config to reject cli actor")
	}

	// 3. Configure IMAP/SMTP as web:ui and verify password masking
	cfgAny, err := emailConfigSet(ctx, map[string]string{
		"account_id":    acc.ID,
		"imap_host":     imapHost,
		"imap_port":     fmt.Sprintf("%d", imapPort),
		"imap_security": "plain",
		"smtp_host":     smtpHost,
		"smtp_port":     fmt.Sprintf("%d", smtpPort),
		"smtp_security": "plain",
		"username":      "dev@company.com",
		"password":      "super-secret-pass",
	})
	if err != nil {
		t.Fatalf("emailConfigSet: %v", err)
	}
	if cfgAny.(EmailConfig).Password != "********" {
		t.Fatalf("expected masked password, got %q", cfgAny.(EmailConfig).Password)
	}

	// 3b. email-test verifies live IMAP handshake against mock server
	testResAny, err := emailConfigTest(ctx, map[string]string{
		"imap_host":     imapHost,
		"imap_port":     fmt.Sprintf("%d", imapPort),
		"imap_security": "plain",
		"username":      "dev@company.com",
		"password":      "super-secret-pass",
	})
	if err != nil {
		t.Fatalf("emailConfigTest: %v", err)
	}
	if !testResAny.(map[string]any)["ok"].(bool) {
		t.Fatalf("expected ok=true from emailConfigTest, got %+v", testResAny)
	}

	// 4. Sync pulls real message from mock IMAP server and makes it queryable as ConnectorItem
	syncRes, err := syncAccount(ctx, map[string]string{"account_id": acc.ID})
	if err != nil {
		t.Fatalf("syncAccount email: %v", err)
	}
	if syncRes.(map[string]any)["pulled"].(int) != 1 {
		t.Fatalf("expected 1 pulled email, got %+v", syncRes)
	}

	qAny, err := connectorQuery(ctx, map[string]string{"platform": "email", "q": "Budget"})
	if err != nil {
		t.Fatalf("connectorQuery email: %v", err)
	}
	qRes := qAny.(sdk.ConnectorQueryResponse)
	if qRes.Count != 1 || qRes.Items[0].Kind != "email" || qRes.Items[0].Author.ID != "cfo@company.com" {
		t.Fatalf("unexpected queried email ConnectorItem: %+v", qRes)
	}

	// 5. Outbound reply via SMTP delivers cleanly and returns Message-ID
	recAny, err := uiSend(ctx, map[string]string{
		"account_id": acc.ID,
		"chat_id":    "cfo@company.com",
		"chat_name":  "Re: Q4 Budget Approval",
		"text":       "Approved, looks good.",
	})
	if err != nil {
		t.Fatalf("uiSend email smtp: %v", err)
	}
	rec := recAny.(SendReceipt)
	if rec.Status != "delivered" || rec.Transport != "smtp" || !strings.Contains(rec.MessageID, "@roami.local") {
		t.Fatalf("unexpected smtp receipt: %+v", rec)
	}
	if !strings.Contains(getSMTPBody(), "Approved, looks good.") {
		t.Fatalf("mock SMTP server did not receive body, got: %q", getSMTPBody())
	}
}
