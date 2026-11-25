package model

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestApplyUserVisibleModelToLog(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(c, constant.ContextKeyUserVisibleModel, "vendor/source")
	other := NewLogOther()
	other.SetPublic("requested_model", "vendor/source")
	other.SetPublic("effective_model", "vendor/target")
	other.SetPublic("upstream_model_name", "provider-native-target")

	modelName, other := applyUserVisibleModelToLog(c, "vendor/target", other)
	snap := other.Snapshot()

	assert.Equal(t, "vendor/source", modelName)
	assert.NotContains(t, snap, "effective_model")
	assert.NotContains(t, snap, "upstream_model_name")
	adminInfo := snap["admin_info"].(map[string]any)
	assert.Equal(t, "vendor/source", adminInfo["requested_model"])
	assert.Equal(t, "vendor/target", adminInfo["effective_model"])
	assert.Equal(t, "provider-native-target", adminInfo["upstream_model_name"])
}
