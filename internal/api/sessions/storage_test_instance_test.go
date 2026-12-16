package sessions

import (
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestMain(m *testing.M) { apitest.RunIsolated(m) }
