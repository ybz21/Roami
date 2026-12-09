package agent

import (
	"github.com/ybz21/Roami/internal/agent/mcode"
)

type mcodeAgent struct{}

func init() { Register(mcodeAgent{}) }

func (mcodeAgent) Kind() string             { return "mcode" }
func (mcodeAgent) DisplayName() string      { return "MiniMax Code" }
func (mcodeAgent) Bin() string              { return "mcode" }
func (mcodeAgent) PinsConversationID() bool { return false }
func (mcodeAgent) Descriptor() Descriptor {
	return Descriptor{Command: "mcode", SetupCommand: "mcode login", Interactive: true, CanInstall: true}
}

func (mcodeAgent) InteractiveArgs(opt StartOpts) []string {
	if opt.Model != "" {
		return []string{"--model", opt.Model}
	}
	return nil
}

func (mcodeAgent) OneShotArgs(opt StartOpts) []string {
	args := []string{"exec", "--input", "-"}
	if opt.Model != "" {
		args = append(args, "--model", opt.Model)
	}
	return args
}

func (mcodeAgent) ResumeCommand(id string) string {
	if !mcode.ValidConversationID(id) {
		return ""
	}
	return "mcode --session " + id
}

func (mcodeAgent) DetectConversationID(string) string { return "" }

func (mcodeAgent) ConversationDir(id string) string {
	home := mcode.DefaultHome()
	if home == "" {
		return ""
	}
	session, err := mcode.Lookup(home, id)
	if err != nil {
		return ""
	}
	return session.Directory
}
