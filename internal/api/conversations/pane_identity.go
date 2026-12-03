package conversations

import (
	"strings"
)

func NativeIdentity(hostID, sessionID string) string {
	return "native:" + hostID + ":" + sessionID
}

func IsNativeIdentity(identity string) bool {
	return strings.HasPrefix(identity, "native:")
}
