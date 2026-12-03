package main

import "testing"

// 子命令层不能吃掉「启动服务」这条老路：第一个参数是 flag 时必须放行
func TestRunCLILeavesFlagsAlone(t *testing.T) {
	for _, args := range [][]string{{}, {"-addr", ":13579"}, {"--tls"}} {
		if handled, _ := commandLine.Run(args); handled {
			t.Errorf("%v 不该被子命令层接管", args)
		}
	}
}

func TestAgentBuildDefaultsToRelease(t *testing.T) {
	if agentBuild.Channel != "release" {
		t.Fatal("unflagged builds must default to release")
	}
}

func TestCLIRejectsUnknownHelpWithEmptyCommandWord(t *testing.T) {
	if handled, code := commandLine.Run([]string{"help", "", "unknown"}); !handled || code != 2 {
		t.Fatalf("unknown help topic: handled=%v, code=%d", handled, code)
	}
}
