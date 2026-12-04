package webclient

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

func (web *Connection) LoginInteractive() error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return fmt.Errorf("HUMAN_LOGIN_REQUIRED: authenticate interactively or use the authenticated web API")
	}
	raw, err := web.Request("GET", "/api/pubconfig", nil)
	if err != nil {
		return err
	}
	var options struct {
		Data struct {
			TOTP bool `json:"totp"`
		} `json:"data"`
	}
	if err = json.Unmarshal(raw, &options); err != nil {
		return err
	}
	fmt.Fprint(os.Stderr, "Roami 登录口令 ")
	pass, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	body := map[string]string{"password": string(pass)}
	if options.Data.TOTP {
		fmt.Fprint(os.Stderr, "两步验证码 ")
		code, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			return err
		}
		body["code"] = strings.TrimSpace(code)
	}
	_, err = web.Request("POST", "/api/login", body)
	return err
}
