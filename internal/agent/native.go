package agent

type nativeAgent struct{ BaseAgent }

func init() {
	Register(nativeAgent{
		BaseAgent: NewBase("native", "Roami", "", Capabilities{
			DriverMode:  DriverModeAPI,
			Interactive: true,
			Managed:     true,
			Transcript:  false,
			Models:      true,
			AllowImages: true,
			CanInstall:  false,
		}),
	})
}
