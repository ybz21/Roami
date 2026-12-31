package worldcli

import (
	"io"
	"strings"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
)

// RenderHelp writes localized Chinese help for `roami world` and its subcommands.
func RenderHelp(topic string, w io.Writer) bool {
	switch strings.TrimSpace(topic) {
	case "":
		_ = rootHelpPage().Render(w)
		return true
	case "state":
		_ = stateHelpPage().Render(w)
		return true
	case "catalog":
		_ = catalogHelpPage().Render(w)
		return true
	case "map":
		_ = mapHelpPage().Render(w)
		return true
	case "buy":
		_ = buyHelpPage().Render(w)
		return true
	case "road":
		_ = roadHelpPage().Render(w)
		return true
	case "unlock":
		_ = unlockHelpPage().Render(w)
		return true
	case "propose":
		_ = proposeHelpPage().Render(w)
		return true
	case "blueprints":
		_ = blueprintsHelpPage().Render(w)
		return true
	case "approve":
		_ = approveHelpPage().Render(w)
		return true
	case "reject":
		_ = rejectHelpPage().Render(w)
		return true
	case "undo":
		_ = undoHelpPage().Render(w)
		return true
	default:
		return false
	}
}

func rootHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world",
		Summary: "操作 Roami World 3D 城市（查看状态、片区地图、建筑目录、建造、铺路与蓝图提案）",
		Usage: []string{
			"roami world <命令> [参数]",
			"roami world <命令> --help",
		},
		Sections: []clihelp.Section{
			{
				Title: "命令",
				Entries: []clihelp.Entry{
					{Name: "state", Description: "查看城市资金、声望、等级、已解锁片区与版本号"},
					{Name: "catalog", Description: "筛选查询建筑目录（支持按分类、已解锁与关键词过滤）"},
					{Name: "map", Description: "查看指定 16x16 片区的 ASCII 地形地图与建筑/道路占用"},
					{Name: "buy", Description: "在指定坐标建造建筑"},
					{Name: "road", Description: "批量铺设或清除道路与桥梁"},
					{Name: "unlock", Description: "解锁相邻的 16x16 城市片区"},
					{Name: "propose", Description: "提交原子多步蓝图提案供人类市长审批"},
					{Name: "blueprints", Description: "列出当前待审蓝图提案"},
					{Name: "approve", Description: "批准并原子执行指定待审蓝图"},
					{Name: "reject", Description: "驳回并移除指定待审蓝图"},
					{Name: "undo", Description: "一键回滚上一步城市操作"},
				},
			},
			{
				Title: "通用参数",
				Entries: []clihelp.Entry{
					{Name: "--server URL", Description: "Roami 服务地址（缺省读取 ROAMI_SERVER 或本机配置）"},
					{Name: "--json", Description: "输出机器可读的 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world state"},
			{Name: "roami world map --cx 3 --cz 3"},
			{Name: "roami world catalog --unlocked --category energia"},
			{Name: "roami world propose --summary '南岸风铃木林荫带' --ops '[{\"kind\":\"buy\",\"modelId\":\"vegetacao/ipe_amarelo\",\"x\":52,\"z\":60}]'"},
		},
		More: "roami world <命令> --help",
	}
}

func stateHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world state",
		Summary: "查看城市资金、声望、等级、已解锁片区、建筑数、道路数、待审蓝图数与当前版本号",
		Usage:   []string{"roami world state [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--server URL", Description: "Roami 服务地址（缺省读取 ROAMI_SERVER 或本机配置）"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world state"},
			{Name: "roami world state --json"},
		},
		More: "roami world --help",
	}
}

func catalogHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world catalog",
		Summary: "按分类、解锁等级与关键词筛选建筑目录",
		Usage:   []string{"roami world catalog [--category CAT] [--unlocked] [--search Q] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--category CAT", Description: "按英文或中文分类过滤（如 energia、beira_rio、parques、能源）"},
					{Name: "--unlocked", Description: "自动读取当前城市等级，仅显示已解锁建筑"},
					{Name: "--search Q", Description: "按模型 ID、中文名或效果关键词过滤"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world catalog --unlocked"},
			{Name: "roami world catalog --category energia --search 算力 --json"},
		},
		More: "roami world --help",
	}
}

func mapHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world map",
		Summary: "查看指定 16x16 片区的地形、建筑/道路占用与空闲坐标统计",
		Usage:   []string{"roami world map [--cx 3 --cz 3] [--chunk CHUNK_ID] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--cx N", Description: "片区 X 坐标，范围 0..7（默认 3）"},
					{Name: "--cz N", Description: "片区 Z 坐标，范围 0..7（默认 3）"},
					{Name: "--chunk ID", Description: "片区 ID 简写（如 chunk_3_3），指定后覆盖 --cx/--cz"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Notes: []string{
			"ASCII 图例：.草地  F森林  S沙滩  ~海域  H丘陵  #道路  B建筑（北在上、南在下）。",
		},
		Examples: []clihelp.Entry{
			{Name: "roami world map --cx 3 --cz 3"},
			{Name: "roami world map --chunk chunk_3_4 --json"},
		},
		More: "roami world --help",
	}
}

func buyHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world buy",
		Summary: "在指定世界坐标建造建筑（自动读取最新版本号并生成幂等 opId）",
		Usage:   []string{"roami world buy MODEL_ID --x X --z Z [--rot 0] [--slot 0..3] [--label LABEL] [--op-id ID] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "MODEL_ID", Description: "目录中的建筑模型 ID（位置参数，如 energia/compute_center）"},
					{Name: "--x X", Description: "世界 X 坐标（必填，0..127）"},
					{Name: "--z Z", Description: "世界 Z 坐标（必填，0..127）"},
					{Name: "--rot N", Description: "朝向 0..3（每步顺时针 90°，默认 0）"},
					{Name: "--slot N", Description: "街道点缀物（mobiliario/*）角位 0..3（0=西北, 1=东北, 2=西南, 3=东南；缺省自动分配首个空闲角位）"},
					{Name: "--label TEXT", Description: "建筑自定义名称标签"},
					{Name: "--op-id ID", Description: "自定义幂等操作 ID（缺省自动生成）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world buy vegetacao/ipe_amarelo --x 52 --z 58 --label '滨海风铃木'"},
			{Name: "roami world buy energia/compute_center --x 50 --z 50 --rot 1 --json"},
		},
		More: "roami world --help",
	}
}

func roadHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world road",
		Summary: "批量铺设或清除道路与桥梁（支持 JSON 格子数组或一键直线铺路）",
		Usage: []string{
			"roami world road --cells JSON_ARRAY [--server URL] [--json]",
			"roami world road --from X1,Z1 --to X2,Z2 [--kind asphalt|dirt|bridge|erase] [--server URL] [--json]",
		},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--cells JSON|-", Description: "道路格子 JSON 数组（如 '[{\"x\":55,\"z\":50,\"kind\":\"asphalt\"}]'，或 - 从标准输入读取）"},
					{Name: "--from X1,Z1", Description: "直线铺路起点坐标"},
					{Name: "--to X2,Z2", Description: "直线铺路终点坐标"},
					{Name: "--kind TYPE", Description: "道路类型：asphalt（默认）、dirt、bridge、erase"},
					{Name: "--op-id ID", Description: "自定义操作 ID（缺省自动生成）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Notes: []string{
			"单次最多提交 64 格；--from 与 --to 非同行/同列时自动按水平再垂直的直角折线铺设。",
		},
		Examples: []clihelp.Entry{
			{Name: "roami world road --from 50,55 --to 58,55 --kind asphalt"},
			{Name: "roami world road --cells '[{\"x\":55,\"z\":62,\"kind\":\"bridge\"}]' --json"},
		},
		More: "roami world --help",
	}
}

func unlockHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world unlock",
		Summary: "解锁与现有城市相邻的 16x16 片区",
		Usage:   []string{"roami world unlock CHUNK_ID [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "CHUNK_ID", Description: "片区 ID（位置参数，如 chunk_3_4）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world unlock chunk_3_4"},
			{Name: "roami world unlock chunk_2_3 --json"},
		},
		More: "roami world --help",
	}
}

func proposeHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world propose",
		Summary: "提交原子多步蓝图提案（move / stash / buy），供人类市长在 3D 界面预览并批准",
		Usage:   []string{"roami world propose --summary TEXT --ops JSON_ARRAY [--author ai-mayor] [--ttl SECONDS] [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--summary TEXT", Description: "蓝图提案摘要（必填）"},
					{Name: "--ops JSON|-", Description: "操作列表 JSON 数组，或 - 从标准输入读取（支持 move / stash / buy，必填）"},
					{Name: "--author NAME", Description: "提案作者标识（默认 ai-mayor）"},
					{Name: "--ttl SECONDS", Description: "蓝图有效秒数（缺省由服务端设为 24 小时）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world propose --summary '补齐算力与通信基建' --ops '[{\"kind\":\"buy\",\"modelId\":\"energia/compute_center\",\"x\":50,\"z\":50,\"label\":\"北区算力中心\"}]'"},
		},
		More: "roami world --help",
	}
}

func blueprintsHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world blueprints",
		Summary: "列出当前待审蓝图提案",
		Usage:   []string{"roami world blueprints [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world blueprints"},
			{Name: "roami world blueprints --json"},
		},
		More: "roami world --help",
	}
}

func approveHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world approve",
		Summary: "批准并原子执行指定待审蓝图",
		Usage:   []string{"roami world approve ID [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "ID", Description: "待审蓝图 ID（位置参数）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world approve bp-1234abcd"},
		},
		More: "roami world --help",
	}
}

func rejectHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world reject",
		Summary: "驳回并移除指定待审蓝图",
		Usage:   []string{"roami world reject ID [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "ID", Description: "待审蓝图 ID（位置参数）"},
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world reject bp-1234abcd"},
		},
		More: "roami world --help",
	}
}

func undoHelpPage() clihelp.Page {
	return clihelp.Page{
		Command: "roami world undo",
		Summary: "一键回滚上一步城市建造或布局操作",
		Usage:   []string{"roami world undo [--server URL] [--json]"},
		Sections: []clihelp.Section{
			{
				Title: "参数",
				Entries: []clihelp.Entry{
					{Name: "--server URL", Description: "Roami 服务地址"},
					{Name: "--json", Description: "输出 JSON 格式"},
				},
			},
		},
		Examples: []clihelp.Entry{
			{Name: "roami world undo"},
			{Name: "roami world undo --json"},
		},
		More: "roami world --help",
	}
}
