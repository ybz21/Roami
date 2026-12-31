package worldcli

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const (
	worldSize         = 128
	chunkSize         = 16
	chunksPerAxis     = worldSize / chunkSize
	maxRoadBatchCells = 64
	maxStdinBytes     = 1 << 20
)

// Run executes `roami world <subcommand> ...` and returns a process exit code.
func Run(args []string) int {
	return run(args, os.Stdin, os.Stdout, os.Stderr)
}

func run(args []string, stdin io.Reader, out, stderr io.Writer) int {
	if len(args) == 0 {
		RenderHelp("", out)
		return 0
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		topic := ""
		if args[0] == "help" && len(args) > 1 {
			topic = strings.Join(args[1:], " ")
		}
		if RenderHelp(topic, out) {
			return 0
		}
		fmt.Fprintf(stderr, "未知 world 帮助主题 %q；使用 roami world --help 查看命令\n", topic)
		return 2
	}
	if len(args) > 1 && args[len(args)-1] == "help" {
		if RenderHelp(strings.Join(args[:len(args)-1], " "), out) {
			return 0
		}
	}

	switch args[0] {
	case "state":
		return runState(args[1:], out, stderr)
	case "catalog":
		return runCatalog(args[1:], out, stderr)
	case "map":
		return runMap(args[1:], out, stderr)
	case "buy":
		return runBuy(args[1:], out, stderr)
	case "road":
		return runRoad(args[1:], stdin, out, stderr)
	case "unlock":
		return runUnlock(args[1:], out, stderr)
	case "propose":
		return runPropose(args[1:], stdin, out, stderr)
	case "blueprints":
		return runBlueprints(args[1:], out, stderr)
	case "approve":
		return runApprove(args[1:], out, stderr)
	case "reject":
		return runReject(args[1:], out, stderr)
	case "undo":
		return runUndo(args[1:], out, stderr)
	default:
		fmt.Fprintf(stderr, "未知 world 命令 %q；使用 roami world --help 查看命令\n", args[0])
		return 2
	}
}

func splitFlagsAndPositional(fs *flag.FlagSet, args []string) (flags, positional []string, wantHelp bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return flags, append(positional, args[i+1:]...), wantHelp
		}
		if arg == "-h" || arg == "--help" {
			return flags, positional, true
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		flags = append(flags, arg)
		name, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		f := fs.Lookup(name)
		if f == nil || assigned {
			continue
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return flags, positional, false
}

func hasJSONFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--json" || arg == "-json" || arg == "--json=true" || arg == "-json=true" {
			return true
		}
	}
	return false
}

func newOpID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func normalizeRot(rot int) int {
	return ((rot % 4) + 4) % 4
}

func normalizeRoadKind(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "asphalt", "road":
		return "road", nil
	case "dirt":
		return "dirt", nil
	case "bridge", "ponte":
		return "bridge", nil
	case "erase", "clear", "remove", "none":
		return "clear", nil
	default:
		return "", fmt.Errorf("无效道路类型 %q；可用值：asphalt、dirt、bridge、erase", raw)
	}
}

func parseCoordPair(raw, flagName string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("%s 必须为 x,z 格式（例如 55,50），实际为 %q", flagName, raw)
	}
	x, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	z, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("%s 坐标必须为整数: %q", flagName, raw)
	}
	if x < 0 || x >= worldSize || z < 0 || z >= worldSize {
		return 0, 0, fmt.Errorf("%s 坐标 (%d,%d) 超出世界范围 [0, %d]", flagName, x, z, worldSize-1)
	}
	return x, z, nil
}

func buildRoadLine(x1, z1, x2, z2 int, kind string) ([]RoadOp, error) {
	cells := make([]RoadOp, 0, absInt(x2-x1)+absInt(z2-z1)+1)
	step := func(a, b int) int {
		if a < b {
			return 1
		}
		if a > b {
			return -1
		}
		return 0
	}
	dx := step(x1, x2)
	for x := x1; ; x += dx {
		cells = append(cells, RoadOp{X: x, Z: z1, Kind: kind})
		if x == x2 {
			break
		}
	}
	if z1 != z2 {
		dz := step(z1, z2)
		for z := z1 + dz; ; z += dz {
			cells = append(cells, RoadOp{X: x2, Z: z, Kind: kind})
			if z == z2 {
				break
			}
		}
	}
	if len(cells) > maxRoadBatchCells {
		return nil, fmt.Errorf("单次铺路最多 %d 格，当前线段共 %d 格，请分段执行", maxRoadBatchCells, len(cells))
	}
	return cells, nil
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func parseChunkID(raw string) (int, int, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, 0, "", fmt.Errorf("片区 ID 不能为空（例如 chunk_3_4）")
	}
	if !strings.HasPrefix(trimmed, "chunk_") {
		trimmed = "chunk_" + trimmed
	}
	parts := strings.Split(strings.TrimPrefix(trimmed, "chunk_"), "_")
	if len(parts) != 2 {
		return 0, 0, "", fmt.Errorf("无效片区 ID %q（格式应为 chunk_<cx>_<cz>，cx/cz 在 [0,7]）", raw)
	}
	cx, err1 := strconv.Atoi(parts[0])
	cz, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || cx < 0 || cx >= chunksPerAxis || cz < 0 || cz >= chunksPerAxis {
		return 0, 0, "", fmt.Errorf("无效片区坐标 %q（cx、cz 须为 [0,7] 内整数）", raw)
	}
	return cx, cz, fmt.Sprintf("chunk_%d_%d", cx, cz), nil
}

func readJSONPayload(raw string, stdin io.Reader) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "-" {
		data, err := io.ReadAll(io.LimitReader(stdin, maxStdinBytes+1))
		if err != nil {
			return nil, fmt.Errorf("读取标准输入失败: %w", err)
		}
		if len(data) > maxStdinBytes {
			return nil, fmt.Errorf("标准输入超过 1 MiB 限制")
		}
		return data, nil
	}
	return []byte(trimmed), nil
}

func runState(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world state", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("state", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	if err := renderState(out, state, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runCatalog(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world catalog", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	category := fs.String("category", "", "")
	unlocked := fs.Bool("unlocked", false, "")
	search := fs.String("search", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("catalog", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	cat, err := client.GetCatalog()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	var cityLevel int
	if *unlocked {
		state, err := client.GetState()
		if err != nil {
			writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
			return 1
		}
		cityLevel = state.CityLevel
	}
	view := filterCatalog(cat, strings.TrimSpace(*category), *unlocked, cityLevel, strings.TrimSpace(*search))
	if err := renderCatalog(out, view, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runMap(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world map", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cx := fs.Int("cx", 3, "")
	cz := fs.Int("cz", 3, "")
	chunkFlag := fs.String("chunk", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("map", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	targetCX, targetCZ := *cx, *cz
	if trimmed := strings.TrimSpace(*chunkFlag); trimmed != "" {
		parsedCX, parsedCZ, _, err := parseChunkID(trimmed)
		if err != nil {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", err)
			return 2
		}
		targetCX, targetCZ = parsedCX, parsedCZ
	}
	if targetCX < 0 || targetCX >= chunksPerAxis || targetCZ < 0 || targetCZ >= chunksPerAxis {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--cx 与 --cz 必须在 [0, %d] 范围内", chunksPerAxis-1))
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	chunk, err := client.GetChunkTerrain(targetCX, targetCZ)
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	view, err := buildChunkMapView(chunk, state)
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_MAP_ERROR", err)
		return 1
	}
	if err := renderMap(out, view, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runBuy(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world buy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	x := fs.Int("x", 0, "")
	z := fs.Int("z", 0, "")
	rot := fs.Int("rot", 0, "")
	slot := fs.Int("slot", 0, "")
	label := fs.String("label", "", "")
	opID := fs.String("op-id", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("buy", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) != 1 || strings.TrimSpace(positional[0]) == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须指定 1 个建筑模型 ID，例如：roami world buy residencial/casa_simples --x 52 --z 52"))
		return 2
	}
	provided := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	if !provided["x"] || !provided["z"] {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --x 和 --z 坐标"))
		return 2
	}
	if *x < 0 || *x >= worldSize || *z < 0 || *z >= worldSize {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("坐标 (%d,%d) 超出世界范围 [0, %d]", *x, *z, worldSize-1))
		return 2
	}
	var slotPtr *int
	if provided["slot"] {
		if *slot < 0 || *slot > 3 {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--slot 必须为 0..3（0=西北, 1=东北, 2=西南, 3=东南），实际为 %d", *slot))
			return 2
		}
		v := *slot
		slotPtr = &v
	}

	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	operationID := strings.TrimSpace(*opID)
	if operationID == "" {
		operationID = newOpID("cli-buy")
	}
	res, err := client.Buy(BuyRequest{
		OperationID: operationID,
		Version:     state.Version,
		ModelID:     strings.TrimSpace(positional[0]),
		X:           *x,
		Z:           *z,
		Rot:         normalizeRot(*rot),
		Slot:        slotPtr,
		Label:       strings.TrimSpace(*label),
	})
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_BUY_FAILED", err)
		return 1
	}
	if err := renderBuy(out, res, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runRoad(args []string, stdin io.Reader, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world road", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cellsJSON := fs.String("cells", "", "")
	fromCoord := fs.String("from", "", "")
	toCoord := fs.String("to", "", "")
	kindFlag := fs.String("kind", "asphalt", "")
	opID := fs.String("op-id", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("road", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}

	hasCells := strings.TrimSpace(*cellsJSON) != ""
	hasLine := strings.TrimSpace(*fromCoord) != "" || strings.TrimSpace(*toCoord) != ""
	if hasCells && hasLine {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--cells 不能与 --from/--to 同时使用"))
		return 2
	}
	if !hasCells && !hasLine {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --cells JSON_ARRAY 或 --from x1,z1 --to x2,z2"))
		return 2
	}

	var cells []RoadOp
	if hasCells {
		payload, err := readJSONPayload(*cellsJSON, stdin)
		if err != nil {
			writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", err)
			return 2
		}
		if err := json.Unmarshal(payload, &cells); err != nil {
			writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", fmt.Errorf("解析 --cells JSON 数组失败: %w", err))
			return 2
		}
		if len(cells) == 0 {
			writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", fmt.Errorf("--cells 不能为空数组"))
			return 2
		}
		if len(cells) > maxRoadBatchCells {
			writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", fmt.Errorf("单次铺路最多 %d 格，当前为 %d 格", maxRoadBatchCells, len(cells)))
			return 2
		}
		for i := range cells {
			if cells[i].X < 0 || cells[i].X >= worldSize || cells[i].Z < 0 || cells[i].Z >= worldSize {
				writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", fmt.Errorf("cells[%d] 坐标 (%d,%d) 超出世界范围 [0, %d]", i, cells[i].X, cells[i].Z, worldSize-1))
				return 2
			}
			// Preserve explicit empty kind as "clear" when user sends raw cells JSON.
			if strings.TrimSpace(cells[i].Kind) == "" {
				cells[i].Kind = "clear"
			} else {
				norm, err := normalizeRoadKind(cells[i].Kind)
				if err != nil {
					writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", fmt.Errorf("cells[%d]: %w", i, err))
					return 2
				}
				cells[i].Kind = norm
			}
		}
	} else {
		if strings.TrimSpace(*fromCoord) == "" || strings.TrimSpace(*toCoord) == "" {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--from 与 --to 必须成对提供"))
			return 2
		}
		x1, z1, err := parseCoordPair(*fromCoord, "--from")
		if err != nil {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", err)
			return 2
		}
		x2, z2, err := parseCoordPair(*toCoord, "--to")
		if err != nil {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", err)
			return 2
		}
		kind, err := normalizeRoadKind(*kindFlag)
		if err != nil {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", err)
			return 2
		}
		cells, err = buildRoadLine(x1, z1, x2, z2, kind)
		if err != nil {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", err)
			return 2
		}
	}

	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	operationID := strings.TrimSpace(*opID)
	if operationID == "" {
		operationID = newOpID("cli-road")
	}
	res, err := client.UpdateRoads(RoadsRequest{
		OperationID: operationID,
		Version:     state.Version,
		Cells:       cells,
	})
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_ROAD_FAILED", err)
		return 1
	}
	if err := renderRoad(out, res, len(cells), *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runUnlock(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world unlock", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("unlock", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) != 1 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须指定 1 个片区 ID，例如：roami world unlock chunk_3_4"))
		return 2
	}
	_, _, districtID, err := parseChunkID(positional[0])
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", err)
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	res, err := client.UnlockDistrict(UnlockDistrictRequest{
		Version:    state.Version,
		DistrictID: districtID,
	})
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_UNLOCK_FAILED", err)
		return 1
	}
	if err := renderUnlock(out, districtID, res, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runPropose(args []string, stdin io.Reader, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world propose", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	summary := fs.String("summary", "", "")
	opsJSON := fs.String("ops", "", "")
	author := fs.String("author", "ai-mayor", "")
	ttl := fs.Int64("ttl", 0, "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("propose", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	trimmedSummary := strings.TrimSpace(*summary)
	if trimmedSummary == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --summary 提案摘要"))
		return 2
	}
	if strings.TrimSpace(*opsJSON) == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --ops JSON 数组（或 --ops - 从标准输入读取）"))
		return 2
	}
	if *ttl < 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--ttl 不能为负数"))
		return 2
	}
	payload, err := readJSONPayload(*opsJSON, stdin)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", err)
		return 2
	}
	var ops []BlueprintOp
	if err := json.Unmarshal(payload, &ops); err != nil {
		writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", fmt.Errorf("解析 --ops JSON 数组失败: %w", err))
		return 2
	}
	if len(ops) == 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", fmt.Errorf("--ops 至少需要包含 1 条操作（move / stash / buy）"))
		return 2
	}
	for i := range ops {
		kind := strings.ToLower(strings.TrimSpace(ops[i].Kind))
		if kind != "move" && kind != "stash" && kind != "buy" {
			writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", fmt.Errorf("ops[%d].kind 无效 %q；仅支持 move、stash、buy", i, ops[i].Kind))
			return 2
		}
		ops[i].Kind = kind
		ops[i].Rot = normalizeRot(ops[i].Rot)
	}

	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	authorVal := strings.TrimSpace(*author)
	if authorVal == "" {
		authorVal = "ai-mayor"
	}
	res, err := client.SubmitBlueprint(SubmitBlueprintRequest{
		Author:      authorVal,
		Summary:     trimmedSummary,
		BaseVersion: state.Version,
		TTLSeconds:  *ttl,
		Ops:         ops,
	})
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_PROPOSE_FAILED", err)
		return 1
	}
	if err := renderPropose(out, res, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runBlueprints(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world blueprints", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("blueprints", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	if err := renderBlueprints(out, state, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runApprove(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world approve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("approve", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) != 1 || strings.TrimSpace(positional[0]) == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须指定 1 个蓝图 ID，例如：roami world approve bp-123456"))
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	res, err := client.ApproveBlueprint(strings.TrimSpace(positional[0]), state.Version)
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_APPROVE_FAILED", err)
		return 1
	}
	if err := renderApprove(out, res, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runReject(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world reject", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("reject", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) != 1 || strings.TrimSpace(positional[0]) == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须指定 1 个蓝图 ID，例如：roami world reject bp-123456"))
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	res, err := client.RejectBlueprint(strings.TrimSpace(positional[0]), state.Version)
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REJECT_FAILED", err)
		return 1
	}
	if err := renderReject(out, res, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runUndo(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("world undo", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("undo", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	state, err := client.GetState()
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_REQUEST_FAILED", err)
		return 1
	}
	restored, err := client.Undo(state.Version)
	if err != nil {
		writeError(out, stderr, *asJSON, "WORLD_UNDO_FAILED", err)
		return 1
	}
	if err := renderUndo(out, restored, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}
