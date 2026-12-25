package agent

type nativeAgent struct{ BaseAgent }

func init() {
	Register(nativeAgent{
		BaseAgent: NewBase("native", "Roami", "", Capabilities{
			DriverMode:  DriverModeAPI,
			Interactive: true,
			Managed:     true,
			Transcript:  true,
			Models:      true,
			AllowImages: true,
			CanInstall:  false,
		}),
	})
}
