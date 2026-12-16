package agent

type nativeAgent struct{}

func init() { Register(nativeAgent{}) }

func (nativeAgent) Kind() string                       { return "native" }
func (nativeAgent) DisplayName() string                { return "Roami" }
func (nativeAgent) Bin() string                        { return "" }
func (nativeAgent) PinsConversationID() bool           { return false }
func (nativeAgent) InteractiveArgs(StartOpts) []string { return nil }
func (nativeAgent) OneShotArgs(StartOpts) []string     { return nil }
func (nativeAgent) ResumeCommand(string) string        { return "" }
func (nativeAgent) DetectConversationID(string) string { return "" }
func (nativeAgent) ConversationDir(string) string      { return "" }

func (nativeAgent) Descriptor() Descriptor {
	return Descriptor{
		Kind:        "native",
		DisplayName: "Roami",
		DriverMode:  DriverModeAPI,
		Interactive: true,
		Managed:     true,
		Models:      true,
		CanInstall:  false,
	}
}
