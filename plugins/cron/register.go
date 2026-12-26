// 自注册:manifest 与实现同住本包,import 即生效(见 sdk.RegisterBuiltin)。
package cron

import (
	"github.com/ybz21/Roami/pkg/plugin/manifest"
	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

func init() { sdk.RegisterBuiltin(Manifest(), Activate) }

func Manifest() manifest.Manifest {
	return manifest.Manifest{
		ManifestVersion: 1,
		ID:              "roam.cron",
		Publisher:       "roam",
		Name:            "cron",
		Icon:            "cron",
		DisplayName:     manifest.LocaleText{"zh-CN": "定时任务", "en-US": "Cron"},
		Version:         "0.2.0",
		Description: manifest.LocaleText{
			"zh-CN": "内置定时任务：按 cron 排期自动执行命令或启动 Agent，内置常驻调度器随 Roami 自动运行。",
			"en-US": "Run commands or launch agents on a cron schedule. The built-in scheduler runs automatically with Roami.",
		},
		Runtime: manifest.Runtime{Kind: "builtin"},
		ActivationEvents: []string{
			"onCommand:cron.add", "onCommand:cron.list", "onCommand:cron.remove",
			"onCommand:cron.enable", "onCommand:cron.disable",
			"onCommand:cron.run", "onCommand:cron.runs", "onCommand:cron.preview",
			"onCommand:cron.tick", "onCommand:cron.serve",
		},
		Contributes: manifest.Contribs{
			Commands: []manifest.CommandContrib{
				{ID: "cron.add", Title: manifest.LocaleText{"zh-CN": "添加/更新一个定时任务", "en-US": "Add or update a scheduled task"}},
				{ID: "cron.list", Title: manifest.LocaleText{"zh-CN": "列出定时任务与下次触发时间", "en-US": "List scheduled tasks and next run times"}},
				{ID: "cron.remove", Title: manifest.LocaleText{"zh-CN": "删除一个定时任务", "en-US": "Remove a scheduled task"}},
				{ID: "cron.enable", Title: manifest.LocaleText{"zh-CN": "启用一个定时任务", "en-US": "Enable a scheduled task"}},
				{ID: "cron.disable", Title: manifest.LocaleText{"zh-CN": "停用一个定时任务", "en-US": "Disable a scheduled task"}},
				{ID: "cron.run", Title: manifest.LocaleText{"zh-CN": "立即触发一个任务(不改动排期)", "en-US": "Run a task now (schedule untouched)"}},
				{ID: "cron.runs", Title: manifest.LocaleText{"zh-CN": "查看执行记录(每次触发的结果、会话、输出)", "en-US": "Show run history (result, session, output)"}},
				{ID: "cron.preview", Title: manifest.LocaleText{"zh-CN": "预览一条 cron 表达式接下来几次触发", "en-US": "Preview upcoming fire times for a cron expression"}},
				{ID: "cron.tick", Title: manifest.LocaleText{"zh-CN": "巡检到期任务（可用 --names 指定范围）", "en-US": "Fire due tasks (--names selects a scope)"}},
				{ID: "cron.serve", Title: manifest.LocaleText{"zh-CN": "常驻调度器（可用 --names 指定范围）", "en-US": "Resident scheduler (--names selects a scope)"}},
			},
		},
	}
}
