package device

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
)

func Run(args []string) int {
	if len(args) == 0 {
		args = []string{"help"}
	}
	return runADB(args)
}
func runADB(args []string) int {
	const bin = "adb"
	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "调用 %s 失败: %v\n", bin, err)
		return 1
	}
	return 0
}
