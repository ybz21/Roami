package okrcli

import (
	"io"
	"strings"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
)

func RenderHelp(topic string, w io.Writer) bool {
	switch strings.TrimSpace(topic) {
	case "":
		_ = rootHelpPage().Render(w)
		return true
	case "show":
		_ = showHelpPage().Render(w)
		return true
	case "dashboard":
		_ = dashboardHelpPage().Render(w)
		return true
	case "dashboard show":
		_ = dashboardShowHelpPage().Render(w)
		return true
	case "dashboard add":
		_ = dashboardUpsertHelpPage("add").Render(w)
		return true
	case "dashboard update":
		_ = dashboardUpsertHelpPage("update").Render(w)
		return true
	case "dashboard remove", "dashboard delete":
		_ = dashboardRemoveHelpPage().Render(w)
		return true
	case "metric":
		_ = metricHelpPage().Render(w)
		return true
	case "metric list":
		_ = metricListHelpPage().Render(w)
		return true
	case "metric read":
		_ = metricReadHelpPage().Render(w)
		return true
	case "metric record":
		_ = metricRecordHelpPage().Render(w)
		return true
	case "metric add":
		_ = metricUpsertHelpPage("add").Render(w)
		return true
	case "metric update":
		_ = metricUpsertHelpPage("update").Render(w)
		return true
	case "metric remove", "metric delete":
		_ = metricRemoveHelpPage().Render(w)
		return true
	case "update":
		_ = updateHelpPage().Render(w)
		return true
	case "sync":
		_ = syncHelpPage().Render(w)
		return true
	case "validate":
		_ = validateHelpPage().Render(w)
		return true
	default:
		return false
	}
}

func rootHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr",
		Summary: "读写项目 OKR 目标、数据看板结构与指标观测数据",
		Usage: []string{
			"roami okr <命令> [参数]",
			"roami okr <命令> --help",
		},
		Sections: []clihelp.Section{
			{
				Title: "命令",
				Entries: []clihelp.Entry{
					{Name: "show", Description: "读取当前项目的 O / KR / 指标定义与当前最新观测值"},
					{Name: "dashboard", Description: "查看与增删改数据看板组件或 HTML 指标白名单"},
					{Name: "metric", Description: "列出、定义、修改、删除及读写确认指标观测数据"},
					{Name: "update", Description: "读取本地 okr.json 并同步保存到宿主"},
					{Name: "sync", Description: "校验并确认 .roami/okr/ 中的本地文件变更"},
					{Name: "validate", Description: "只读校验 .roami/okr/ 快照、配置与看板完整性"},
				},
			},
			{
				Title: "通用参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省自动读取环境变量 ROAMI_PROJECT_ID）"},
					{Name: "--server URL", Description: "Roami 服务地址（缺省读取 ROAMI_SERVER 或本机配置）"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr show"},
			{Name: "roami okr dashboard show"},
			{Name: "roami okr metric add --id daily-views --name '每日播放' --unit 次 --target 500 --chart bar"},
			{Name: "roami okr metric record --metric daily-views --value 420 --evidence materials/stats.json"},
			{Name: "roami okr metric record --batch materials/daily-batch.json"},
			{Name: "roami okr validate"},
		},
		More: "roami okr <命令> --help",
	}
}

func showHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr show",
		Summary: "读取当前项目的 O / KR / 指标定义与当前最新观测值",
		Usage:   []string{"roami okr show [--project ID] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr show"},
			{Name: "roami okr show --project proj_123 --json"},
		},
		More: "roami okr --help",
	}
}

func dashboardHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr dashboard",
		Summary: "查看与增删改数据看板组件或 HTML 指标白名单",
		Usage:   []string{"roami okr dashboard <show|add|update|remove> [参数]"},
		Sections: []clihelp.Section{
			{
				Title: "命令",
				Entries: []clihelp.Entry{
					{Name: "show", Description: "查看看板结构、组件/HTML 指标白名单与各指标最新序列"},
					{Name: "add", Description: "新增看板组件（Schema1）或向 HTML 看板白名单添加指标（Schema2）"},
					{Name: "update", Description: "更新看板组件属性或调整 HTML 看板指标白名单"},
					{Name: "remove", Description: "删除看板组件或从 HTML 看板白名单移除指标"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr dashboard show --json"},
			{Name: "roami okr dashboard add --id reach-bar --type metricTrend --title '触达量' --metrics views,clicks --chart bar"},
			{Name: "roami okr dashboard update --add-metrics impressions"},
			{Name: "roami okr dashboard remove --id reach-bar"},
		},
		More: "roami okr dashboard <命令> --help",
	}
}

func dashboardShowHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr dashboard show",
		Summary: "查看看板结构、组件/HTML 白名单与各指标确认数据点数",
		Usage:   []string{"roami okr dashboard show [--project ID] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr dashboard show"},
			{Name: "roami okr dashboard show --project proj_123 --json"},
		},
		More: "roami okr dashboard --help",
	}
}

func dashboardUpsertHelpPage(mode string) clihelp.Page {
	summary := "新增看板组件（Schema1）或向 HTML 看板白名单添加指标（Schema2）"
	if mode == "update" {
		summary = "更新看板组件属性（Schema1）或调整 HTML 看板指标白名单（Schema2）"
	}
	typeDesc := "组件类型：metricTrend（默认）、keyResults、nextAction"
	if mode == "update" {
		typeDesc = "组件类型：metricTrend、keyResults、nextAction（未指定参数保留原值）"
	}
	return clihelp.Page{
		Command: "roami okr dashboard " + mode,
		Summary: summary,
		Usage: []string{
			"roami okr dashboard " + mode + " [--project ID] --id WIDGET_ID [--type metricTrend|keyResults|nextAction] [--title TEXT] [--metrics ID1,ID2] [--krs KR1,KR2] [--chart line|bar] [--group NAME] [--order N] [--description TEXT] [--json]",
			"roami okr dashboard " + mode + " [--project ID] [--add-metrics ID1,ID2] [--remove-metrics ID3] [--json]",
		},
		Sections: []clihelp.Section{
			{
				Title: "组件参数（Schema1）",
				Entries: []clihelp.Entry{
					{Name: "--id WIDGET_ID", Description: "组件 ID"},
					{Name: "--type TYPE", Description: typeDesc},
					{Name: "--title TEXT", Description: "组件标题"},
					{Name: "--metrics IDS", Description: "逗号分隔的指标 ID 列表（留空表示全部指标）"},
					{Name: "--krs IDS", Description: "逗号分隔的 KR ID 列表（keyResults 类型使用）"},
					{Name: "--chart TYPE", Description: "图表类型：line 或 bar（metricTrend 类型使用）"},
					{Name: "--group NAME", Description: "分组名称"},
					{Name: "--order N", Description: "展示顺序（数值越小越靠前）"},
					{Name: "--description TEXT", Description: "组件说明"},
				},
			},
			{
				Title: "HTML 白名单参数（Schema2）",
				Entries: []clihelp.Entry{
					{Name: "--add-metrics IDS", Description: "向 dashboard.html.metricIds 添加逗号分隔的指标 ID"},
					{Name: "--remove-metrics IDS", Description: "从 dashboard.html.metricIds 移除逗号分隔的指标 ID"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr dashboard " + mode + " --id views-bar --type metricTrend --title '每日播放' --metrics daily-views --chart bar --order 1"},
			{Name: "roami okr dashboard " + mode + " --add-metrics daily-views"},
		},
		More: "roami okr dashboard --help",
	}
}

func dashboardRemoveHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr dashboard remove",
		Summary: "删除看板组件（Schema1）或从 HTML 看板白名单移除指标（Schema2）",
		Usage: []string{
			"roami okr dashboard remove [--project ID] --id WIDGET_ID [--server URL] [--json]",
			"roami okr dashboard remove [--project ID] --metrics ID1,ID2 [--server URL] [--json]",
		},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--id WIDGET_ID", Description: "要删除的 Schema1 看板组件 ID"},
					{Name: "--metrics IDS", Description: "要从 Schema2 HTML 看板白名单移除的指标 ID（逗号分隔）"},
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr dashboard remove --id views-bar"},
			{Name: "roami okr dashboard remove --metrics temp-metric"},
		},
		More: "roami okr dashboard --help",
	}
}

func metricHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr metric",
		Summary: "定义、查询与写入 OKR 数据看板指标",
		Usage:   []string{"roami okr metric <list|read|record|add|update|remove> [参数]"},
		Sections: []clihelp.Section{
			{
				Title: "命令",
				Entries: []clihelp.Entry{
					{Name: "list", Description: "列出全部指标定义、目标及最新观测值"},
					{Name: "read", Description: "读取看板确认指标历史序列"},
					{Name: "record", Description: "写入单条或批量确认指标观测并立即刷新看板"},
					{Name: "add", Description: "新增指标定义并默认加入数据看板"},
					{Name: "update", Description: "更新已有指标的名称、单位、目标、方向或说明"},
					{Name: "remove", Description: "删除未被引用的指标定义（保留历史观测）"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr metric list"},
			{Name: "roami okr metric read --days 14"},
			{Name: "roami okr metric add --id daily-views --name '每日播放' --unit 次 --target 500"},
			{Name: "roami okr metric record --metric daily-views --value 420 --date 2026-12-17 --evidence materials/report.json"},
			{Name: "roami okr metric record --batch materials/daily-batch.json"},
		},
		More: "roami okr metric <命令> --help",
	}
}

func metricListHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr metric list",
		Summary: "列出项目全部指标定义、目标及最新观测值",
		Usage:   []string{"roami okr metric list [--project ID] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr metric list"},
			{Name: "roami okr metric list --json"},
		},
		More: "roami okr metric --help",
	}
}

func metricReadHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr metric read",
		Summary: "读取看板确认指标历史序列",
		Usage:   []string{"roami okr metric read [--project ID] [--metric ID] [--days N] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--metric ID", Description: "按指标 ID 过滤"},
					{Name: "--days N", Description: "仅查看最近 N 天（含今天，按 Asia/Shanghai 日期）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr metric read --days 14"},
			{Name: "roami okr metric read --metric stars --days 7 --json"},
		},
		More: "roami okr metric --help",
	}
}

func metricRecordHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr metric record",
		Summary: "写入单条或批量确认指标观测并立即刷新看板",
		Usage: []string{
			"roami okr metric record [--project ID] --metric ID --value NUM [--date YYYY-MM-DD] [--evidence REL_PATH] [--note TEXT] [--server URL] [--json]",
			"roami okr metric record [--project ID] --batch FILE|- [--server URL] [--json]",
		},
		Sections: []clihelp.Section{
			{
				Title: "单条写入参数",
				Entries: []clihelp.Entry{
					{Name: "--metric ID", Description: "指标 ID（必填）"},
					{Name: "--value NUM", Description: "观测数值，支持整数与浮点数（必填）"},
					{Name: "--date YYYY-MM-DD", Description: "观测日期（缺省为 Asia/Shanghai 当天）"},
					{Name: "--evidence REL_PATH", Description: "项目内证据文件相对路径（宿主将校验文件并记录 SHA256）"},
					{Name: "--note TEXT", Description: "补充说明"},
				},
			},
			{
				Title: "批量写入参数",
				Entries: []clihelp.Entry{
					{Name: "--batch PATH|-", Description: "JSON 数组或 {\"items\":[...]} 文件路径，或 - 从标准输入读取（最多 100 条，原子提交）"},
				},
			},
			{
				Title: "通用参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Notes: []string{
			"重复提交完全相同的 (metric, date, value, evidence, note) 自动幂等去重，不会写入重复观测。",
			"同日更正值会追加新版本，看板自动采用当日最新确认值并保留审计历史。",
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr metric record --metric stars --value 128 --date 2026-12-17 --evidence materials/github.json"},
			{Name: "roami okr metric record --batch materials/daily-batch.json --json"},
			{Name: "echo '[{\"metricId\":\"stars\",\"value\":128}]' | roami okr metric record --batch -"},
		},
		More: "roami okr metric --help",
	}
}

func metricUpsertHelpPage(mode string) clihelp.Page {
	summary := "新增指标定义并默认加入数据看板"
	if mode == "update" {
		summary = "更新已有指标的名称、单位、目标、方向或说明"
	}
	return clihelp.Page{
		Command: "roami okr metric " + mode,
		Summary: summary,
		Usage:   []string{"roami okr metric " + mode + " [--project ID] --id ID [--name NAME] [--unit UNIT] [--source manual|github] [--repo OWNER/REPO] [--field stars|forks] [--target NUM] [--clear-target] [--direction up|down] [--description TEXT] [--dashboard=true|false] [--widget WIDGET_ID] [--chart line|bar] [--group NAME] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--id ID", Description: "指标稳定 ID（必填，字母开头，允许字母/数字/-/_）"},
					{Name: "--name NAME", Description: "指标显示名称（add 时必填）"},
					{Name: "--unit UNIT", Description: "计量单位（如 个、次、%、秒）"},
					{Name: "--source SRC", Description: "数据来源：manual（默认）或 github"},
					{Name: "--repo OWNER/REPO", Description: "GitHub 公开仓库（source=github 时必填）"},
					{Name: "--field FIELD", Description: "GitHub 字段：stars 或 forks"},
					{Name: "--target NUM", Description: "指标参考目标值"},
					{Name: "--clear-target", Description: "清除指标参考目标值"},
					{Name: "--direction DIR", Description: "指标方向：up（越高越好）或 down（越低越好）"},
					{Name: "--description TEXT", Description: "指标口径与说明"},
					{Name: "--dashboard BOOL", Description: "是否同步加入看板（add 默认 true）"},
					{Name: "--widget WIDGET_ID", Description: "Schema1 看板：关联或创建指定 metricTrend 组件"},
					{Name: "--chart TYPE", Description: "Schema1 看板图表类型：line 或 bar"},
					{Name: "--group NAME", Description: "Schema1 看板分组名称"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr metric add --id daily-views --name '每日播放' --unit 次 --target 500 --direction up --chart bar"},
			{Name: "roami okr metric update --id daily-views --target 1000 --description '已核验播放量'"},
		},
		More: "roami okr metric --help",
	}
}

func metricRemoveHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr metric remove",
		Summary: "删除未被引用的指标定义并清理看板引用（保留历史观测）",
		Usage:   []string{"roami okr metric remove [--project ID] --id ID [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--id ID", Description: "要删除的指标 ID（必填）"},
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Notes: []string{
			"被 KR 或 Connector 绑定的指标，以及最后一个剩余指标不允许删除。",
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr metric remove --id temp-metric"},
		},
		More: "roami okr metric --help",
	}
}

func updateHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr update",
		Summary: "读取本地 okr.json 并同步保存到宿主",
		Usage:   []string{"roami okr update [--project ID] --file PATH [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--file PATH", Description: "本地 okr.json 路径，或 - 从标准输入读取（必填）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Notes: []string{
			"自动对齐宿主当前修订号；当直接编辑项目内 .roami/okr/okr.json 产生待确认变更时，自动走宿主同步接口确认。",
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr update --file .roami/okr/okr.json"},
			{Name: "roami okr update --project proj_123 --file ./okr.json --json"},
		},
		More: "roami okr --help",
	}
}

func syncHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr sync",
		Summary: "校验并确认 .roami/okr/ 中的本地文件变更",
		Usage:   []string{"roami okr sync [--project ID] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr sync"},
			{Name: "roami okr sync --project proj_123 --json"},
		},
		More: "roami okr --help",
	}
}

func validateHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr validate",
		Summary: "只读校验 .roami/okr/ 快照、本地文件与看板指标完整性",
		Usage:   []string{"roami okr validate [--project ID] [--strict] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--strict", Description: "存在未同步本地变更时返回非零退出码（适合 CI 门禁）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr validate"},
			{Name: "roami okr validate --strict --json"},
		},
		More: "roami okr --help",
	}
}
