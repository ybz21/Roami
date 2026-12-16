package runtime

import "github.com/ybz21/Roami/internal/envcfg"

// BridgeEnvAliases 把 ROAMI_* 与 ROAM_* 互补齐。幂等，进程启动时调一次。
func BridgeEnvAliases() { envcfg.BridgeAliases() }
