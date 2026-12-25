package agent

const (
	InitialPromptPositional = "positional"
	InitialPromptFlag       = "flag"
	InitialPromptDeferred   = "deferred"

	DriverModeTerm = "term"
	DriverModeAPI  = "api"
)

// Descriptor is the UI and discovery contract for a registered harness.
type Descriptor struct {
	Kind              string       `json:"kind"`
	DisplayName       string       `json:"displayName"`
	DriverMode        string       `json:"driverMode,omitempty"`
	PromptFlag        string       `json:"promptFlag,omitempty"`
	InitialPromptMode string       `json:"initialPromptMode,omitempty"`
	SetupCommand      string       `json:"setupCommand,omitempty"`
	Command           string       `json:"command"`
	Interactive       bool         `json:"interactive"`
	Managed           bool         `json:"managed"`
	Models            bool         `json:"models"`
	CanInstall        bool         `json:"canInstall"`
	Capabilities      Capabilities `json:"capabilities"`
}

type Package struct {
	Name          string
	Tag           string
	IgnoreScripts bool
}

func Describe(a Agent) Descriptor {
	d := Descriptor{Kind: a.Kind(), DisplayName: a.DisplayName(), Command: a.Bin(), Interactive: true}
	if custom, ok := a.(interface{ Descriptor() Descriptor }); ok {
		d = custom.Descriptor()
		d.Kind, d.DisplayName = a.Kind(), a.DisplayName()
	}
	if caps, ok := a.(interface{ Capabilities() Capabilities }); ok {
		d.Capabilities = caps.Capabilities()
	}
	if _, ok := a.(interface{ ModelConfiguration() }); ok {
		d.Models = true
	}
	if flag, ok := a.(interface{ PromptFlag() string }); ok {
		d.PromptFlag = flag.PromptFlag()
	}
	if source, ok := a.(interface{ InitialPromptMode() string }); ok {
		if mode := source.InitialPromptMode(); mode != "" {
			d.InitialPromptMode = mode
		}
	}
	if d.DriverMode == "" {
		d.DriverMode = DriverModeTerm
	}
	if d.DriverMode == DriverModeTerm && d.InitialPromptMode == "" {
		d.InitialPromptMode = InitialPromptPositional
		if d.PromptFlag != "" {
			d.InitialPromptMode = InitialPromptFlag
		}
	}
	_, npm := InstallPackage(a.Kind())
	d.CanInstall = d.CanInstall || npm
	d.Managed = true
	d.Capabilities.DriverMode = d.DriverMode
	d.Capabilities.Interactive = d.Interactive
	d.Capabilities.Managed = d.Managed
	d.Capabilities.PinsConvID = a.PinsConversationID()
	d.Capabilities.Models = d.Models
	d.Capabilities.CanInstall = d.CanInstall
	return d
}

// IsAPI reports whether kind is a registered API-driven agent (non-terminal runtime).
func IsAPI(kind string) bool {
	a := Get(kind)
	return a != nil && Describe(a).DriverMode == DriverModeAPI
}

// CLIKinds returns registered terminal-backed CLI agent kinds (excluding API-driven agents).
func CLIKinds() []string {
	var out []string
	for _, kind := range Kinds() {
		if !IsAPI(kind) {
			out = append(out, kind)
		}
	}
	return out
}

func Descriptors() []Descriptor {
	var apiDescs, termDescs []Descriptor
	for _, kind := range Kinds() {
		d := Describe(Get(kind))
		if d.DriverMode == DriverModeAPI {
			apiDescs = append(apiDescs, d)
		} else {
			termDescs = append(termDescs, d)
		}
	}
	return append(apiDescs, termDescs...)
}

func InstallPackage(kind string) (Package, bool) {
	a := Get(kind)
	if source, ok := a.(interface{ InstallPackage() Package }); ok {
		pkg := source.InstallPackage()
		return pkg, pkg.Name != ""
	}
	return Package{}, false
}

func (p Package) Spec() string {
	if p.Tag != "" {
		return p.Name + "@" + p.Tag
	}
	return p.Name
}
