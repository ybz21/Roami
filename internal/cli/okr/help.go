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
	case "metric":
		_ = metricHelpPage().Render(w)
		return true
	case "metric read":
		_ = metricReadHelpPage().Render(w)
		return true
	case "metric record":
		_ = metricRecordHelpPage().Render(w)
		return true
	case "update":
		_ = updateHelpPage().Render(w)
		return true
	default:
		return false
	}
}

func rootHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr",
		Summary: "读写项目 OKR 目标与数据看板指标",
		Usage: []string{
			"roami okr <命令> [参数]",
			"roami okr <命令> --help",
		},
		Sections: []clihelp.Section{
			{
				Title: "命令",
				Entries: []clihelp.Entry{
					{Name: "show", Description: "读取当前项目的 O / KR / 指标定义与当前最新观测值"},
					{Name: "metric read", Description: "读取看板确认指标历史序列"},
					{Name: "metric record", Description: "写入一条确认指标观测并刷新看板"},
					{Name: "update", Description: "读取本地 okr.json 并同步保存到宿主"},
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
			{Name: "roami okr metric read --days 14 --metric stars"},
			{Name: "roami okr metric record --metric stars --value 128 --evidence materials/github.json"},
			{Name: "roami okr update --file .roami/okr/okr.json"},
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

func metricHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami okr metric",
		Summary: "读取与记录 OKR 数据看板指标",
		Usage:   []string{"roami okr metric <read|record> [参数]"},
		Sections: []clihelp.Section{
			{
				Title: "命令",
				Entries: []clihelp.Entry{
					{Name: "read", Description: "读取看板确认指标历史序列"},
					{Name: "record", Description: "写入一条确认指标观测并立即刷新看板"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr metric read --days 14"},
			{Name: "roami okr metric record --metric users --value 42 --date 2026-12-17 --evidence materials/report.json"},
		},
		More: "roami okr metric <命令> --help",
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
		Summary: "写入一条确认指标观测并立即刷新看板",
		Usage:   []string{"roami okr metric record [--project ID] --metric ID --value NUM [--date YYYY-MM-DD] [--evidence REL_PATH] [--note TEXT] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--project ID", Description: "项目 ID（缺省读取 ROAMI_PROJECT_ID）"},
					{Name: "--metric ID", Description: "指标 ID（必填）"},
					{Name: "--value NUM", Description: "观测数值，支持整数与浮点数（必填）"},
					{Name: "--date YYYY-MM-DD", Description: "观测日期（缺省为 Asia/Shanghai 当天）"},
					{Name: "--evidence REL_PATH", Description: "项目内证据文件相对路径（宿主将校验文件并记录 SHA256）"},
					{Name: "--note TEXT", Description: "补充说明"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Notes: []string{
			"重复提交完全相同的 (metric, date, value, evidence, note) 自动幂等去重，不会写入重复观测。",
		},
		Examples: []clihelp.Entry{
			{Name: "roami okr metric record --metric stars --value 128 --date 2026-12-17 --evidence materials/github.json"},
			{Name: "roami okr metric record --metric users --value 56 --note '周报核对' --json"},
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
