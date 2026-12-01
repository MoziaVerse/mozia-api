package controller

import (
	"errors"
	"io"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func PreviewMoziaTaskPluginChannelMigration(c *gin.Context) {
	result, err := model.MigrateLegacyMoziaTaskPluginChannels(nil, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func MigrateMoziaTaskPluginChannels(c *gin.Context) {
	var request struct {
		ChannelIDs []int `json:"channel_ids"`
		DryRun     bool  `json:"dry_run"`
	}
	if c.Request.Body != nil {
		if err := common.DecodeJson(c.Request.Body, &request); err != nil && !errors.Is(err, io.EOF) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}

	result, err := model.MigrateLegacyMoziaTaskPluginChannels(request.ChannelIDs, request.DryRun)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !request.DryRun && result.MigratedCount > 0 {
		migratedIDs := make([]int, 0, result.MigratedCount)
		for _, item := range result.Items {
			if item.Migrated {
				migratedIDs = append(migratedIDs, item.ChannelID)
			}
		}
		recordManageAudit(c, "channel.migrate_task_plugins", map[string]any{
			"migrated_count": result.MigratedCount,
			"channel_ids":    migratedIDs,
		})
	}
	common.ApiSuccess(c, result)
}
