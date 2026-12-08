package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	_ "github.com/QuantumNous/new-api/plugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMoziaVideoChannelsResolveToBuiltInTaskPlugins(t *testing.T) {
	assert.Equal(t, "SeedanceCompatible-Videos", constant.ChannelTypeNames[constant.ChannelTypeMoziaSeedanceVideos])
	require.Greater(t, len(constant.ChannelBaseURLs), constant.ChannelTypeMoziaSeedanceVideos)

	for _, platform := range []constant.TaskPlatform{"seedance", "204"} {
		adaptor := GetTaskAdaptor(platform)
		require.NotNil(t, adaptor, platform)
		assert.Equal(t, "SeedanceCompatible-Videos", adaptor.GetChannelName())
	}

	assert.Equal(t, "Artsapi", constant.ChannelTypeNames[constant.ChannelTypeMoziaArtsapi])
	assert.Equal(t, "https://ai.artsapi.com", constant.ChannelBaseURLs[constant.ChannelTypeMoziaArtsapi])

	for _, platform := range []constant.TaskPlatform{"artsapi", "206"} {
		adaptor := GetTaskAdaptor(platform)
		require.NotNil(t, adaptor, platform)
		assert.Equal(t, "ArtsAPI", adaptor.GetChannelName())
	}

	adaptor := GetTaskAdaptor("moziah3")
	require.NotNil(t, adaptor)
	assert.Equal(t, "Mozia H3", adaptor.GetChannelName())
	assert.Equal(t, []string{
		"minimax/minimax-h3-t2va",
		"minimax/minimax-h3-fl2va",
		"minimax/minimax-h3-ref2va",
		"minimax/minimax-h3-fl2va-lora",
		"minimax/minimax-h3-ref2va-lora",
	}, adaptor.GetModelList())
}
