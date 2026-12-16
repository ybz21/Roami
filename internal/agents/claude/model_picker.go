package claude

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	"github.com/ybz21/Roami/internal/modelgateway/catalog"
)

var claudePickerRow = regexp.MustCompile(`^\s*(❯\s*)?([0-9]+)\.\s+(.+?)\s+(?:✔\s+)?From gateway\s*$`)

var claudePickerActiveRow = regexp.MustCompile(`^\s*❯\s*([0-9]+)\.\s+`)

var claudePickerMoreBelow = regexp.MustCompile(`^\s*↓\s+[0-9]+\s+more\s*$`)

var claudePickerUnavailable = errors.New("SESSION_MODEL_PICKER_UNCONFIRMED")

var claudePickerNotOpened = errors.New("SESSION_MODEL_PICKER_NOT_OPENED")

var claudePickerStyle = regexp.MustCompile(`\x1b\[[0-9:;]*m`)

const claudePickerRetryHint = "Resend your message to try again"

func (s Session) claudePickerTargets(ctx context.Context, id, currentID string, settings []byte, allowMetered bool) (record.ClaudePickerModel, record.ClaudePickerModel, error) {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	gateway, err := s.claudeGateway(ctx, id, allowMetered)
	var profile struct {
		Environment map[string]string `json:"env"`
	}
	if err != nil || json.Unmarshal(settings, &profile) != nil ||
		strings.TrimRight(profile.Environment["ANTHROPIC_BASE_URL"], "/") != strings.TrimRight(gateway.BaseURL, "/") {
		return record.ClaudePickerModel{}, record.ClaudePickerModel{}, claudePickerUnavailable
	}
	models := claudePickerModels(gateway)
	target := models[id]
	if target.NativeID == "" {
		return record.ClaudePickerModel{}, record.ClaudePickerModel{}, claudePickerUnavailable
	}
	return target, models[currentID], nil
}

func claudePickerModels(gateway claudeGatewayCatalog) map[string]record.ClaudePickerModel {
	hidden := catalog.HiddenGatewayMembers(gateway.Models)
	models := make(map[string]record.ClaudePickerModel, len(gateway.Models))
	visibleLabels := map[string]int{}
	for _, model := range gateway.Models {
		if !model.IsEnabled() || model.HiddenAtGateway(hidden) {
			continue
		}
		label := gateway.PublishedModelNames[model.ID]
		if label == "" {
			label = model.Name
		}
		visibleLabels[label]++
		wire := gateway.PublishedModelIDs[model.ID]
		if wire == "" {
			wire = model.GatewayAlias
			if wire == "" {
				wire = gateway.QualifiedModelIDs[model.ID]
			}
			if wire == "" {
				wire = model.ID
			}
		}
		models[model.ID] = record.ClaudePickerModel{Display: label, NativeID: agentproviders.ClaudeGatewayModelID(wire)}
	}
	for id, model := range models {
		if model.Display == "" || visibleLabels[model.Display] != 1 || strings.ContainsAny(model.Display+model.NativeID, "\r\n\t`") {
			delete(models, id)
		}
	}
	return models
}

const ClaudeModelSessionOnlyHint = "s to use this session only · Enter to save · Esc to cancel"

const claudeModelEffortHint = "←/→ to adjust · "
const claudeModelNavigationHint = "↓ to navigate · Enter to save · Esc to cancel"
const claudeModelSearchHint = "↑/↓ to navigate · s to use this session only · / to search · Enter to save · Esc to cancel"

type claudeModelPicker struct {
	selected     int
	destination  int
	moreBelow    bool
	navigateOnly bool
}

func claudePickerScreen(screen, model string) (claudeModelPicker, bool) {
	lines := strings.Split(screen, "\n")
	start := -1
	var menu claudeModelPicker
	for index, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "Select model" && index+1 < len(lines) &&
			strings.TrimSpace(lines[index+1]) == "Your pick is the default for new sessions. For other models, use --model." {
			start = index
			menu = claudeModelPicker{}
			continue
		}
		if start < 0 {
			continue
		}
		footer := strings.TrimPrefix(line, claudeModelEffortHint)
		switch footer {
		case claudeModelNavigationHint, ClaudeModelSessionOnlyHint, claudeModelSearchHint:
			menu.navigateOnly = footer == claudeModelNavigationHint
			return menu, menu.selected > 0 && strings.TrimSpace(strings.Join(lines[index+1:], "\n")) == ""
		}
		if row := claudePickerActiveRow.FindStringSubmatch(line); row != nil {
			menu.selected, _ = strconv.Atoi(row[1])
		}
		if row := claudePickerRow.FindStringSubmatch(line); row != nil && strings.TrimSpace(row[3]) == model {
			menu.destination, _ = strconv.Atoi(row[2])
		}
		menu.moreBelow = menu.moreBelow || claudePickerMoreBelow.MatchString(line)
	}
	return claudeModelPicker{}, false
}

func claudePickerConfirmation(screen, model string) bool {
	_, tail, ok := strings.Cut(screen, "Switch model?")
	if !ok || strings.Contains(tail, "s to use this session only") {
		return false
	}
	for _, line := range strings.Split(tail, "\n") {
		line = strings.TrimSpace(line)
		if line == "❯ 1. Yes, switch to "+model {
			return true
		}
	}
	return false
}

func (s Session) operateClaudePicker(ctx context.Context, binding record.SessionBinding, model record.ClaudePickerModel, resume, repairAnchor *record.ClaudeModelAnchor) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	entered := false
	err := s.Host.WithExclusivePaneInput(ctx, binding, func(scoped Host) error {
		entered = true
		s.Host = scoped
		return s.runClaudePicker(ctx, binding, model, resume, repairAnchor)
	})
	if !entered && resume == nil {
		return claudePickerNotOpened
	}
	return err
}

func (s Session) runClaudePicker(ctx context.Context, binding record.SessionBinding, model record.ClaudePickerModel, resume, repairAnchor *record.ClaudeModelAnchor) error {
	capture := func() (string, error) {
		return s.Host.CaptureExecutionPane(binding, false, false)
	}
	safePane := func() bool {
		actual, err := s.Host.PaneBinding(binding.ID, false)
		if err != nil || actual.ResourceID() != binding.ResourceID() ||
			actual.PID != binding.PID || actual.Directory != binding.Directory || !ClaudeCapabilityProcess(binding) {
			return false
		}
		attached, err := s.Host.ExecutionAttached(binding)
		return err == nil && !attached
	}
	send := func(keys ...string) error {
		if !safePane() {
			return claudePickerUnavailable
		}
		return s.Host.SendExecutionKeys(binding, keys...)
	}
	screen, err := capture()
	if resume != nil {
		// A retry may use the reserved chooser, but cannot open another one.
		current, anchored := ClaudeModelCheckpoint(binding)
		_, visible := claudePickerScreen(screen, model.Display)
		if err != nil || !anchored || current != *resume || !visible || !safePane() {
			return claudePickerUnavailable
		}
	} else {
		if err != nil || !safePane() {
			return claudePickerNotOpened
		}
		if repairAnchor != nil {
			actual, ok := ClaudeModelCheckpoint(binding)
			if !ok || actual != *repairAnchor {
				return claudePickerNotOpened
			}
		}
		retryHint := !claudeEmptyPrompt(screen)
		if retryHint {
			styled, captureErr := s.Host.CaptureExecutionPane(binding, true, false)
			if captureErr != nil || !ClaudeContinuationInputReady(styled) || !safePane() {
				return claudePickerNotOpened
			}
		}
		if err = s.Host.SubmitExecutionPane(binding, "/model", false); err != nil {
			return err
		}
		// Verify the retry hint was replaced before submitting anything.
		if retryHint && !claudePickerInputReady(ctx, capture) {
			return claudePickerUnavailable
		}
		// A second Enter on the chooser saves a profile-wide default.
		if err = send("Enter"); err != nil {
			return err
		}
	}
	selected, direction := 0, "Down"
	confirmationSent, choosing := false, true
	navigationStarted := false
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return claudePickerUnavailable
		case <-tick.C:
		}
		screen, err = capture()
		if err != nil {
			return err
		}
		if !choosing {
			if strings.Contains(screen, "Set model to "+model.Display+" for this session only") && claudeEmptyPrompt(screen) {
				return nil
			}
			if !confirmationSent && claudePickerConfirmation(screen, model.Display) {
				if err = send("Enter"); err != nil {
					return err
				}
				confirmationSent = true
			}
			continue
		}
		menu, ok := claudePickerScreen(screen, model.Display)
		if !ok {
			continue
		}
		if menu.navigateOnly {
			if !navigationStarted {
				if err = send("Down"); err != nil {
					return err
				}
				navigationStarted = true
			}
			continue
		}
		if menu.selected == selected {
			continue
		}
		selected = menu.selected
		if menu.destination == selected {
			if err = send("s"); err != nil {
				return err
			}
			choosing = false
			continue
		}
		if menu.destination > 0 && menu.destination < selected || menu.destination == 0 && !menu.moreBelow {
			direction = "Up"
		}
		if direction == "Up" && selected == 1 {
			_ = send("Escape")
			return claudePickerUnavailable
		}
		if err = send(direction); err != nil {
			return err
		}
	}
}

func claudeEmptyPrompt(screen string) bool {
	index, text := claudePickerPrompt(screen)
	return index >= 0 && text == ""
}

func ClaudeContinuationInputReady(styled string) bool {
	screen := claudePickerStyle.ReplaceAllString(styled, "")
	index, text := claudePickerPrompt(screen)
	if index < 0 {
		return false
	}
	if text == "" || claudeRouteRetryPrompt(styled) {
		return true
	}
	if text == claudePickerRetryHint {
		return false
	}

	// Claude draws its suggestion in faint text while the actual input is empty.
	line := strings.Split(styled, "\n")[index]
	return claudePromptTextIsAllDim(line, text)
}

// ClaudeLegacyUnstyledPromptReady checks whether an unstyled capture from a
// legacy roami-term host sits at a bordered Claude composer prompt without a
// modal picker or retry dialog. Callers must only use this fallback when the
// native host returned no ANSI SGR styling at all and the pane is detached.
func ClaudeLegacyUnstyledPromptReady(screen string) bool {
	index, text := claudePickerPrompt(screen)
	if index < 0 {
		return false
	}
	return text != claudePickerRetryHint
}

func claudePromptTextIsAllDim(styledLine, expected string) bool {
	if expected == "" {
		return true
	}
	// Strip up to and including the prompt marker while tracking SGR dim state.
	dim := false
	afterPrompt := false
	var visible strings.Builder
	for i := 0; i < len(styledLine); {
		if styledLine[i] == 0x1b && i+1 < len(styledLine) && styledLine[i+1] == '[' {
			end := i + 2
			for end < len(styledLine) && (styledLine[end] >= '0' && styledLine[end] <= '9' || styledLine[end] == ';' || styledLine[end] == ':') {
				end++
			}
			if end < len(styledLine) && styledLine[end] == 'm' {
				dim = applySGRDim(dim, styledLine[i+2:end])
				i = end + 1
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(styledLine[i:])
		i += size
		if !afterPrompt {
			if r == '❯' {
				afterPrompt = true
			}
			continue
		}
		if unicode.IsSpace(r) {
			visible.WriteRune(r)
			continue
		}
		if !dim {
			return false
		}
		visible.WriteRune(r)
	}
	return afterPrompt && strings.TrimSpace(visible.String()) == expected
}

func applySGRDim(dim bool, raw string) bool {
	if raw == "" {
		return false
	}
	parts := strings.Split(raw, ";")
	for i := 0; i < len(parts); i++ {
		code := 0
		if parts[i] != "" {
			parsed, err := strconv.Atoi(parts[i])
			if err != nil {
				continue
			}
			code = parsed
		}
		switch code {
		case 0, 22:
			dim = false
		case 2:
			dim = true
		case 38, 48, 58:
			if i+1 < len(parts) {
				switch parts[i+1] {
				case "5":
					i += 2
				case "2":
					i += 4
				}
			}
		}
	}
	return dim
}

func claudePickerPrompt(screen string) (int, string) {
	lines := strings.Split(screen, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		text, ok := strings.CutPrefix(strings.TrimSpace(lines[index]), "❯")
		if !ok {
			continue
		}
		if index > 0 && index+1 < len(lines) {
			before, after := strings.TrimSpace(lines[index-1]), strings.TrimSpace(lines[index+1])
			if before != "" && after != "" && strings.Trim(before, "─") == "" && strings.Trim(after, "─") == "" {
				return index, strings.TrimSpace(text)
			}
		}
		break
	}
	return -1, ""
}

func claudeRouteRetryPrompt(styled string) bool {
	screen := claudePickerStyle.ReplaceAllString(styled, "")
	index, text := claudePickerPrompt(screen)
	return index >= 0 && text == claudePickerRetryHint && strings.Contains(screen, "MODEL_ROUTE_NO_AVAILABLE_MEMBER") &&
		claudePromptTextIsAllDim(strings.Split(styled, "\n")[index], claudePickerRetryHint)
}

func claudePickerInputReady(ctx context.Context, capture func() (string, error)) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		screen, err := capture()
		if err != nil {
			return false
		}
		_, text := claudePickerPrompt(screen)
		if text == "/model" {
			return ctx.Err() == nil
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}
