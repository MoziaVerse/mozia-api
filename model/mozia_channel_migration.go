package model

import (
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

type MoziaTaskPluginChannelMigrationItem struct {
	ChannelID         int      `json:"channel_id"`
	Name              string   `json:"name"`
	Status            int      `json:"status"`
	FromType          int      `json:"from_type"`
	ToType            int      `json:"to_type"`
	TaskPluginKey     string   `json:"task_plugin_key,omitempty"`
	BaseURL           string   `json:"base_url,omitempty"`
	BaseURLBackfilled bool     `json:"base_url_backfilled,omitempty"`
	Models            []string `json:"models,omitempty"`
	Migrated          bool     `json:"migrated"`
	SkippedReason     string   `json:"skipped_reason,omitempty"`
}

type MoziaTaskPluginChannelMigrationResult struct {
	DryRun         bool                                  `json:"dry_run"`
	CandidateCount int                                   `json:"candidate_count"`
	MigratedCount  int                                   `json:"migrated_count"`
	SkippedCount   int                                   `json:"skipped_count"`
	Items          []MoziaTaskPluginChannelMigrationItem `json:"items"`
}

var (
	moziaMigratedPluginKeys = []string{"seedance", "artsapi", "moziah3", "qwen-image", "matrix-tts"}
	moziaQwenImageModels    = []string{"qwen/qwen-image", "qwen/qwen-image-edit", "qwen-image-2512", "qwen-image-edit-2511"}
	moziaMatrixTTSModels    = []string{"matrix-tts-v1", "matrix-tts-v1-hd", "matrix-tts-v1-test", "voxcpm2", "index-tts-v2"}
)

func legacyMoziaChannelPluginMapping(ch *Channel) (pluginKey string, defaultBaseURL string, ok bool) {
	if ch == nil {
		return "", "", false
	}
	switch ch.Type {
	case constant.ChannelTypeMoziaSeedanceVideos:
		return "seedance", "", true
	case constant.ChannelTypeMoziaArtsapi:
		return "artsapi", "https://ai.artsapi.com", true
	case constant.ChannelTypeMoziaH3, constant.ChannelTypeMoziaH3VDN:
		return "moziah3", "", true
	case constant.ChannelTypeOpenAI:
		models := ch.GetModels()
		if len(models) == 0 {
			return "", "", false
		}
		allQwenImage := true
		allMatrixTTS := true
		for _, raw := range models {
			lower := strings.ToLower(strings.TrimSpace(raw))
			if lower == "" {
				return "", "", false
			}
			if !slices.Contains(moziaQwenImageModels, lower) {
				allQwenImage = false
			}
			if !slices.Contains(moziaMatrixTTSModels, lower) {
				allMatrixTTS = false
			}
		}
		if allQwenImage {
			return "qwen-image", "", true
		}
		if allMatrixTTS {
			return "matrix-tts", "", true
		}
		return "", "", false
	default:
		return "", "", false
	}
}

// MigrateLegacyMoziaTaskPluginChannels converts legacy Mozia channels
// (204 -> seedance, 206 -> artsapi, 207 -> moziah3, plus dedicated OpenAI-type
// Qwen Image -> qwen-image and Matrix TTS -> matrix-tts channels) into upstream
// type-61 ChannelTypeTaskPlugin channels bound by setting.task_plugin_key.
// When channelIDs is empty, all remaining candidate channels are selected.
func MigrateLegacyMoziaTaskPluginChannels(channelIDs []int, dryRun bool) (*MoziaTaskPluginChannelMigrationResult, error) {
	if DB == nil {
		return nil, fmt.Errorf("database is not initialized")
	}

	normalizedIDs := make([]int, 0, len(channelIDs))
	for _, id := range channelIDs {
		if id <= 0 {
			return nil, fmt.Errorf("channel id must be positive: %d", id)
		}
		if !slices.Contains(normalizedIDs, id) {
			normalizedIDs = append(normalizedIDs, id)
		}
	}
	slices.Sort(normalizedIDs)

	explicitSelection := len(normalizedIDs) > 0
	var channels []Channel
	query := DB.Order("id ASC")
	if explicitSelection {
		if err := query.Where("id IN ?", normalizedIDs).Find(&channels).Error; err != nil {
			return nil, err
		}
		if len(channels) != len(normalizedIDs) {
			found := make(map[int]struct{}, len(channels))
			for i := range channels {
				found[channels[i].Id] = struct{}{}
			}
			for _, id := range normalizedIDs {
				if _, ok := found[id]; !ok {
					return nil, fmt.Errorf("channel %d not found", id)
				}
			}
		}
	} else {
		candidateTypes := []int{
			constant.ChannelTypeOpenAI,
			constant.ChannelTypeMoziaSeedanceVideos,
			constant.ChannelTypeMoziaArtsapi,
			constant.ChannelTypeMoziaH3,
			constant.ChannelTypeMoziaH3VDN,
		}
		if err := query.Where("type IN ?", candidateTypes).Find(&channels).Error; err != nil {
			return nil, err
		}
	}

	result := &MoziaTaskPluginChannelMigrationResult{
		DryRun: dryRun,
		Items:  make([]MoziaTaskPluginChannelMigrationItem, 0, len(channels)),
	}
	candidateIDs := make([]int, 0, len(channels))

	for i := range channels {
		ch := &channels[i]
		pluginKey, defaultBaseURL, isLegacy := legacyMoziaChannelPluginMapping(ch)
		baseURL := strings.TrimSpace(ch.GetBaseURL())
		if !isLegacy {
			if !explicitSelection {
				continue
			}
			item := MoziaTaskPluginChannelMigrationItem{
				ChannelID: ch.Id,
				Name:      ch.Name,
				Status:    ch.Status,
				FromType:  ch.Type,
				ToType:    ch.Type,
				BaseURL:   baseURL,
				Models:    ch.GetModels(),
			}
			existingKey := strings.TrimSpace(ch.GetSetting().TaskPluginKey)
			if ch.Type == constant.ChannelTypeTaskPlugin && slices.Contains(moziaMigratedPluginKeys, existingKey) {
				item.TaskPluginKey = existingKey
				item.SkippedReason = "already_migrated"
			} else {
				item.SkippedReason = "not_legacy_mozia_task_channel"
			}
			result.SkippedCount++
			result.Items = append(result.Items, item)
			continue
		}

		backfill := baseURL == "" && defaultBaseURL != ""
		effectiveBaseURL := baseURL
		if backfill {
			effectiveBaseURL = defaultBaseURL
		}
		result.CandidateCount++
		candidateIDs = append(candidateIDs, ch.Id)
		result.Items = append(result.Items, MoziaTaskPluginChannelMigrationItem{
			ChannelID:         ch.Id,
			Name:              ch.Name,
			Status:            ch.Status,
			FromType:          ch.Type,
			ToType:            constant.ChannelTypeTaskPlugin,
			TaskPluginKey:     pluginKey,
			BaseURL:           effectiveBaseURL,
			BaseURLBackfilled: backfill,
			Models:            ch.GetModels(),
		})
	}

	if dryRun || len(candidateIDs) == 0 {
		return result, nil
	}

	migratedByID := make(map[int]bool, len(candidateIDs))
	err := DB.Transaction(func(tx *gorm.DB) error {
		for _, id := range candidateIDs {
			var current Channel
			if err := lockForUpdate(tx).First(&current, id).Error; err != nil {
				return err
			}
			pluginKey, defaultBaseURL, isLegacy := legacyMoziaChannelPluginMapping(&current)
			if !isLegacy {
				continue
			}

			setting := current.GetSetting()
			setting.TaskPluginKey = pluginKey
			current.SetSetting(setting)
			current.Type = constant.ChannelTypeTaskPlugin

			updates := map[string]any{
				"type":    constant.ChannelTypeTaskPlugin,
				"setting": current.Setting,
			}
			if strings.TrimSpace(current.GetBaseURL()) == "" && defaultBaseURL != "" {
				baseCopy := defaultBaseURL
				current.BaseURL = &baseCopy
				updates["base_url"] = current.BaseURL
			}
			if err := tx.Model(&Channel{}).Where("id = ?", current.Id).Updates(updates).Error; err != nil {
				return err
			}
			if err := current.UpdateAbilities(tx); err != nil {
				return err
			}
			migratedByID[current.Id] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	for i := range result.Items {
		item := &result.Items[i]
		if migratedByID[item.ChannelID] {
			item.Migrated = true
			result.MigratedCount++
		} else if item.SkippedReason == "" {
			item.SkippedReason = "already_migrated"
			result.SkippedCount++
		}
	}

	if result.MigratedCount > 0 {
		InitChannelCache()
		InvalidateTaskAliasView()
		InvalidatePricingCache()
		BumpSyncTopic(SyncTopicChannels)
	}
	return result, nil
}
