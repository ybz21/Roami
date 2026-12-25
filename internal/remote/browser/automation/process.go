package automation

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ybz21/Roami/internal/browsertabs"
	"github.com/ybz21/Roami/internal/deviceactivity"
	"github.com/ybz21/Roami/internal/storage"
)

//go:embed launcher.sh
var launcher string

//go:embed driver.mjs
var driver string

//go:embed operation-receipts.mjs
var operationReceipts string

//go:embed browser-observation.mjs
var browserObservation string

//go:embed scoped-cdp.mjs
var scopedCDP string

//go:embed file-upload.mjs
var fileUpload string

//go:embed cdp-session.mjs
var cdpSession string

//go:embed page-snapshot.mjs
var pageSnapshot string

//go:embed page-actions.mjs
var pageActions string

//go:embed batch-runner.mjs
var batchRunner string

// Run keeps Playwright and its daemon behind the same public executable.
func Run(args []string) error {
	content := strings.ReplaceAll(launcher, "@@DRIVER@@", driver)
	content = strings.ReplaceAll(content, "@@OPERATION_RECEIPTS@@", operationReceipts)
	content = strings.ReplaceAll(content, "@@BROWSER_OBSERVATION@@", browserObservation)
	content = strings.ReplaceAll(content, "@@SCOPED_CDP@@", scopedCDP)
	content = strings.ReplaceAll(content, "@@FILE_UPLOAD@@", fileUpload)
	content = strings.ReplaceAll(content, "@@CDP_SESSION@@", cdpSession)
	content = strings.ReplaceAll(content, "@@PAGE_SNAPSHOT@@", pageSnapshot)
	content = strings.ReplaceAll(content, "@@PAGE_ACTIONS@@", pageActions)
	content = strings.ReplaceAll(content, "@@BATCH_RUNNER@@", batchRunner)
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" || args[0] == "--version" {
		cmd := exec.Command("bash", append([]string{"-s", "--"}, args...)...)
		cmd.Stdin = strings.NewReader(content)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd.Run()
	}
	paths, err := storage.ResolvePaths("", "")
	if err != nil {
		return err
	}

	if len(args) > 0 && args[0] == "_tab-event" {
		if len(args) < 2 {
			return browsertabs.ErrInvalid
		}
		var e browsertabs.Event
		if err := json.Unmarshal([]byte(args[1]), &e); err != nil {
			return err
		}
		result, err := browsertabs.Apply(paths.Data, e)
		if err != nil {
			return err
		}
		if e.SessionID != "" && (e.Action == "create" || e.Action == "start" || e.Action == "finish") {
			evType := "operation_finish"
			inFlight := false
			if e.Action == "create" || e.Action == "start" {
				evType = "operation_start"
				inFlight = e.Action == "start"
			}
			_, _ = deviceactivity.Apply(paths.Data, deviceactivity.Event{
				SessionID:    e.SessionID,
				DeviceKind:   deviceactivity.DeviceBrowser,
				ResourceID:   e.TargetID,
				ResourceName: e.Title,
				URL:          e.URL,
				Action:       e.ActionSummary,
				OperationID:  e.Token,
				InFlight:     inFlight,
				EventType:    evType,
			})
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}

	if len(args) > 0 && args[0] == "new" {
		release, err := browsertabs.CreationLock(paths.Data)
		if err != nil {
			return err
		}
		defer release()
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	dir := filepath.Join(paths.Data, "cache", "chrome", hash[:16])
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "launcher")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		f, e := os.CreateTemp(dir, "launcher-*")
		if e != nil {
			return e
		}
		defer os.Remove(f.Name())
		if _, e = f.WriteString(content); e != nil {
			f.Close()
			return e
		}
		if e = f.Chmod(0700); e != nil {
			f.Close()
			return e
		}
		if e = f.Close(); e != nil {
			return e
		}
		if e = os.Rename(f.Name(), path); e != nil {
			return e
		}
	}
	cmd := exec.Command("bash", append([]string{path}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "ROAMI_HOME="+paths.Home, "ROAMI_DATA="+paths.Data)
	if binary, err := os.Executable(); err == nil {
		cmd.Env = append(cmd.Env, "ROAMI_CHROME_CATALOG_BIN="+binary)
	}
	return cmd.Run()
}
