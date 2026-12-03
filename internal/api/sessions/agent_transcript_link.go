package sessions

import (
	"log"

	"github.com/ybz21/Roami/internal/api/command"
)

// linkAgentSession 把关联落进台账。sessions 表归 CLI 写（单写者），所以走子命令。
// 记不上不是错误：空着顶多重开时给个空壳。
func (a *Handler) linkAgentSession(sess, uuid, kind string) {
	if out, err := a.CLI.Run("db", "link-agent", sess, uuid, kind); err != nil {
		log.Printf("关联会话对话失败 %s → %s (%s): %s", sess, uuid, kind, command.StripANSI(out))
	}
}
