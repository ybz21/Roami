// Package cron registers the legacy roam.cron commands with the plugin host.
package cron

import (
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

func Activate(_ *sdk.Ctx) sdk.Plugin {
	commands := map[string]sdk.CommandHandler{"serve": serve}
	for _, name := range []string{"add", "list", "remove", "enable", "disable", "run", "runs", "preview", "tick"} {
		command := name
		commands[command] = func(ctx *sdk.Ctx, args map[string]string) (any, error) {
			return ctx.BuiltinCron(command, args)
		}
	}
	return sdk.Plugin{Commands: commands}
}

func serve(ctx *sdk.Ctx, args map[string]string) (any, error) {
	for {
		_, err := ctx.BuiltinCron("tick", args)
		if err != nil {
			if strings.Contains(err.Error(), "CRON_JOB_SCOPE") {
				return nil, err
			}
			ctx.Logf("cron tick: %v", err)
		}
		time.Sleep(15 * time.Second)
	}
}
